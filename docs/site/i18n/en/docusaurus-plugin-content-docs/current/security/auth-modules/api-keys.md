---
title: API Key Auth (modules/apikey)
sidebar_label: API Key Auth
description: Complete guide to wiring panGOlin's modules/apikey—cross-3-DB migrations, plugging into identity.Pipeline and X-API-Key extraction, enforcing the creator permission ceiling via Authorizer, zero-downtime rotation, revocation hooks, and expiry reminders.
---

> **Where You Are in the Architecture**: `External Service / CI / Webhook (X-API-Key: pgak_...) →` **`[ modules/apikey (Verifier + Permission-Ceiling Authorizer) ]`** `→ PrincipalService enters Business Endpoints`
>
> **Recommended Prerequisites**: Read [Built-in Auth Modules Overview](overview.md) and [Authorization](../authorization.mdx) first.

:::tip[New in v0.3.0]
`modules/apikey` and `modules/apikey/database` are added in **v0.3.0**, implemented with 100% Go standard library crypto across **PostgreSQL, MySQL 8.4, and SQLite**.
:::

## Why Shouldn't Automated Systems Reuse Human Passwords or Long-Lived JWTs?

1. **Over-privileged blast radius**: A leaked human credential grants an attacker everything that engineer can do.
2. **Clean auditing and independent revocation**: Automated callers receive `PrincipalService` (`apikey:<id>`) so they can be audited, rotated, or revoked without affecting any human account.
3. **Zero privilege escalation**: When creating a key, `modules/apikey` verifies that the creator holds every single requested permission—attempting to mint a key with a permission the creator lacks immediately fails with `ErrPermissionEscalation`.

---

## Step 1: Apply Migration (`4500001_apikey.sql`) & Register Permissions

```go title="Apply API Key migration and register apikeys.read / apikeys.manage ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func bootstrapAPIKeySchema(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) (*policy.Registry, error) {
	sources := migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4500001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "apikey", Directory: "apikey"},
	}); err != nil {
		return nil, err
	}
	return policy.NewRegistry(
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
	)
}
```

---

## Step 2: Wire `apikey.Service` into `identity.Pipeline` and `Authorizer`

`*apikey.Service` implements **`security/identity.Verifier`** directly and provides **`Authorizer(base)`** to enforce the granted permission ceiling:

```go title="Full wiring: Store → Service → Pipeline → X-API-Key Extractor → Ceiling Authorizer ✅"
package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func wireAPIKeyModule(
	db *sql.DB,
	dialect dbport.Dialect,
	jwtVerifier secid.Verifier,
	baseAuthz policy.Authorizer,
) (*apikey.Service, *secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. Create the cross-3-DB Store
	store, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. Create API Key Service with revocation and expiry hooks
	svc, err := apikey.NewService(apikey.Config{
		Store: store,
		OnRevoked: func(ctx context.Context, target scope.ScopeRef, keyID string) {
			// e.g. disconnect active realtime connections in modules/realtime
			slog.Info("api key revoked", "tenant", target.TenantID, "key_id", keyID)
		},
		OnExpiring: func(ctx context.Context, k apikey.APIKey) error {
			// e.g. email or webhook alert to the key owner
			slog.Info("api key expiring soon", "key_id", k.ID, "name", k.Name, "expires_at", k.ExpiresAt)
			return nil
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. Register svc directly into identity.Pipeline alongside your JWT verifier
	pipe, err := secid.NewPipeline(jwtVerifier, svc)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 4. Define an X-API-Key extractor and compose strictly-one credential extraction
	apiKeyExtractor := func(r *http.Request) (secid.Credential, bool, error) {
		raw := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if raw == "" {
			return secid.Credential{}, false, nil
		}
		return secid.Credential{Kind: secid.APIKeyKind, Value: raw}, true, nil
	}
	creds := transport.OneCredential(transport.BearerCredentials(), apiKeyExtractor)

	// 5. Critical step: wrap your base authorizer with svc.Authorizer!
	//    - API key callers (PrincipalService, "apikey:<id>") are strictly restricted to their key's Permissions;
	//    - Human callers delegate to baseAuthz normally.
	wrappedAuthz := svc.Authorizer(baseAuthz)

	return svc, pipe, wrappedAuthz, creds, nil
}
```

---

## Step 3: Create an API Key (Enforcing Creator Permission Ceiling)

The caller's `ctx` must hold a trusted ScopeBinding, and the creator must hold `apikeys.manage` plus every permission requested in `CreateRequest.Permissions`:

```go title="Issue an API key bounded by the creator's permissions ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func createAPIKey(ctx context.Context, svc *apikey.Service, creatorAuthz policy.Authorizer) (apikey.IssuedKey, error) {
	exp := time.Now().UTC().Add(30 * 24 * time.Hour)
	issued, err := svc.Create(ctx, creatorAuthz, apikey.CreateRequest{
		Name:        "nightly-erp-sync",
		Permissions: []string{"books.read"},
		ExpiresAt:   &exp,
	})
	// Note: issued.Secret (pgak_<8hex>_<random>) is returned ONCE here; the DB stores only its SHA-256 hash!
	return issued, err
}
```

---

## Step 4: Rotate, Revoke, and Schedule Expiry Reminders

```go title="Zero-downtime rotation, instant revocation, and scheduled expiry reminders ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// 1. Zero-downtime rotation: mint a fresh secret while keeping the old secret valid for a 2-hour grace window.
func rotateAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) (apikey.IssuedKey, error) {
	return svc.Rotate(ctx, authz, keyID, 2*time.Hour)
}

// 2. Immediate revocation on compromise or retirement (fires OnRevoked hook).
func revokeAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) error {
	return svc.Revoke(ctx, authz, keyID)
}

// 3. Periodic job scanning keys expiring within 7 days (each key is notified at most once via expiry_notified_at).
func notifyExpiringKeysJob(ctx context.Context, svc *apikey.Service, target scope.ScopeRef) error {
	_, err := svc.NotifyExpiring(ctx, target, 7*24*time.Hour)
	return err
}
```

---

## Common Pitfalls

- **❌ Pitfall: Plugging `apiKeySvc` into `identity.Pipeline` without wrapping `apiKeySvc.Authorizer(baseAuthz)`**
  Without wrapping the authorizer, API key requests authenticate as `PrincipalService`, but `baseAuthz` will not check the key's `Permissions` list. Always wire `svc.Authorizer(baseAuthz)`.
- **❌ Pitfall: Sending both `Authorization: Bearer ...` and `X-API-Key: ...` in the same request**
  `transport.OneCredential` fails closed with `ErrAmbiguousCredential` (401) rather than guessing which credential was intended.
- **❌ Pitfall: Logging plaintext secrets or trying to display them again later**
  `APIKey.SecretHash` and `PrevSecretHash` carry `json:"-"`; list UIs display only the non-secret `Prefix` (e.g., `pgak_a1b2c3d4`).

## Next Steps

- Building a developer CLI or desktop client with passwordless Ed25519 authentication? Continue to **[Public-Key Challenge-Response Auth with Out-of-Band Enrollment (`modules/pubkeyauth`)](pubkey-auth.md)**.
