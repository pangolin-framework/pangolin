---
title: API Key Auth (modules/apikey)
sidebar_label: API Keys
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

## Step 2: Wire `apikey.Service` into `identity.Pipeline` and `NewAuthorizer`

`*apikey.Service` implements **`security/identity.Verifier`** directly and provides **`NewAuthorizer(apikey.AuthorizerConfig{...})`** with explicit, decorator-invariant separation of base authorization (`Base`), optional service policy (`ServicePolicy`), and narrowing restrictions (`Restrictions`), while `CreatorAuthority` is configured once on `apikey.Config`:

```go title="Full wiring: Store → Service → Pipeline → X-API-Key Extractor → NewAuthorizer ✅"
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
	restrictions policy.RestrictionChecker,
) (*apikey.Service, *secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. Create the cross-3-DB Store
	store, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. Create API Key Service with an explicit DefaultMode and lifecycle hooks
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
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

	// 5. Compose Base and Restrictions explicitly (*policy.GrantAuthorizer implements both).
	wrappedAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{
		Base:         baseAuthz,
		Restrictions: restrictions,
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	return svc, pipe, wrappedAuthz, creds, nil
}
```

---

## Step 2.5: Creator-Bound Live Authorization, Domain ResourcePolicy & Worker Revalidation

:::tip[New in v0.8.0]
Starting in **v0.8.0**, `modules/apikey` ships additive tri-engine migration **`4920001_apikey_authority_mode.sql`** distinguishing **`AuthorityModeIndependentService`** (standalone service credentials; existing rows explicitly backfill to this mode) from **`AuthorityModeCreatorBound`** (live creator-bound authorization). In `AuthorityModeCreatorBound`, every `Verify`, `Authorize`, `Rotate`, `CurrentKey`, and `Revalidate` enforces `KeyValid AND CreatorActiveAndAdmitted AND CreatorCurrentlyAuthorized(permission) AND KeyCeilingContains(permission) AND RestrictionsPermit`; removing the creator's Allow grant or suspending the account denies immediately, and missing providers fail closed at startup.
:::

```go title="Wire Creator-bound API Keys, ResourcePolicy, and transactional Worker Revalidation ✅"
package main

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func wireCreatorBoundAPIKey(
	store apikey.Store,
	idSvc *modid.Service,
	scopeReg *scope.Registry,
	ga *policy.GrantAuthorizer,
) (*apikey.Service, policy.Authorizer, error) {
	creatorAuth, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(ctx context.Context, tenantID string, p scope.PrincipalRef) error {
			if p.Kind != secid.PrincipalUser {
				return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
			}
			return idSvc.CheckAccountActive(ctx, tenantID, p.ID)
		}),
		Membership:  scopeReg,
		Permissions: ga,
	})
	if err != nil {
		return nil, nil, err
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: creatorAuth,
	})
	if err != nil {
		return nil, nil, err
	}
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{
		Base:         ga,
		Restrictions: ga,
	})
	if err != nil {
		return nil, nil, err
	}
	return svc, authz, nil
}

// Combine policy.Require + svc.CurrentKey(ctx) inside domain use cases (permissions do not imply resource authorization).
func checkDomainResource(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, ownsResource func(userID string) bool) error {
	return policy.Require(ctx, authz, "deployments.write", func(rCtx context.Context) error {
		k, err := svc.CurrentKey(rCtx)
		if err != nil {
			return err
		}
		if !ownsResource(k.Creator.ID) {
			return scope.ErrDenied
		}
		return nil
	})
}

// Revalidate by non-secret KeyID with row-locking (LockRow: true) inside a trusted worker's final ReadWrite UOW.
func revalidateBeforeActivate(
	ctx context.Context,
	mgr uow.UnitOfWorkManager,
	svc *apikey.Service,
	restrictions policy.RestrictionChecker,
	target scope.ScopeRef,
	keyID string,
) error {
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, err := svc.Revalidate(txCtx, apikey.RevalidateRequest{
			Target:       target,
			KeyID:        keyID,
			Permission:   "deployments.write",
			LockRow:      true,
			Restrictions: restrictions,
		})
		return err
	})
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
	// Note: issued.Secret (<prefix><random>, default pgak_<32 Base62>) is returned ONCE here; the DB stores only its SHA-256 hash!
	return issued, err
}
```

### Scope Narrowing (`ScopePolicy`)

When issuing an API key, `CreateRequest.ScopePolicy` (`identity.KeyScopePolicy`) and `AllowedScopes` restrict which target scopes the key may access:

- **`exact`** (`identity.ScopePolicyExact`, default): restricts the key strictly to its bound `ScopeRef` (`AllowedScopes` must be empty).
- **`subtree`** (`identity.ScopePolicySubtree`): permits the bound `ScopeRef` and its live descendants (requires `apikey.Config.Ancestry`; `AllowedScopes` must be empty).
- **`allowlist`** (`identity.ScopePolicyAllowlist`): permits the bound `ScopeRef` plus explicit same-tenant descendants listed in `AllowedScopes`, re-verifying live ancestry on every check so re-parented scopes fail closed immediately.

API key `Permissions` and `ScopePolicy` act strictly as a credential ceiling intersected via `Service.NewAuthorizer` (and live `CreatorAuthority` in `creator_bound` mode), rather than adding a new `ProviderKind` to `permission_grants`. See [Definitions & Roles §5](../permissions/definitions-and-grants.md) for the full boundary overview.

---

## Step 3.5: Custom Prefix, Configurable Length, and `platform/settings` Integration

:::tip[New in v0.7.0]
Starting in **v0.7.0**, `modules/apikey` uses the industry-standard **`<prefix><random>`** unbiased Base62 (`[0-9A-Za-z]`) format, storing `<prefix><random[:8]>` as the non-secret `APIKey.Prefix` display hint (previously issued keys continue verifying cleanly and upgrade smoothly via `Rotate`). Additive tri-dialect migration **`4910004_apikey_revoke_reason.sql`** and UOW-aware `apikey/database` also add `RevokeWithReason` (`APIKey.RevokeReason`), `ListByCreator` (self-lookup or admin query), `Config.AllowEmptyName`, and `Config.Permissions`.
:::

- **Prefix rules (`ValidatePrefix`)**: Defaults to `"pgak_"`. Accepts 1–32 ASCII characters starting with `[A-Za-z0-9]` followed by `[A-Za-z0-9_-]` (for example `"acme_live_"` or `"sk-acme-"`).
- **Length rules (`ValidateSecretLength`)**: Controls the Base62 random body character length (default `32`, max `128`, min **`30`** so at least 128 bits of unexposed entropy remain after the 8-character display hint).
- **Multi-tenant `platform/settings` integration**: Register `apikey.SettingDefinitions()` (`apikeys.prefix`, `apikeys.secret_length`) into `settings.Service` and pass `Settings: setSvc` to `apikey.Config`:
  - Resolution order: `Locked Config > Organization > Enterprise > Tenant > Global > Config > Default` (`DisallowUserLayer: true` prevents end users holding `settings.write.user` from weakening tenant policy).
  - Settings outages or unregistered keys **fail closed** (no silent fallback to defaults).
  - After updating a tenant's prefix or length, `Rotate` mints the new secret under the updated policy while keeping the prior secret valid for `gracePeriod`.

```go title="Configure per-tenant API Key prefix and secret length via platform/settings ✅"
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireTenantConfigurableAPIKeys(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	cfgReader config.Reader,
	tenantAdminAuthz policy.Authorizer,
) (*apikey.Service, *settings.Service, error) {
	// 1. Register apikeys.prefix and apikeys.secret_length with configuration converters
	defs, err := apikey.SettingDefinitions()
	if err != nil {
		return nil, nil, err
	}
	setStore, err := settingsdb.NewStore(db, dialect, nil)
	if err != nil {
		return nil, nil, err
	}
	prov, err := settings.WithConfiguration(setStore, cfgReader, apikey.SettingConverters())
	if err != nil {
		return nil, nil, err
	}
	memCache, err := cache.NewMemory("app", "v1", 256)
	if err != nil {
		return nil, nil, err
	}
	setSvc, err := settings.NewWithOptions(prov, memCache, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		return nil, nil, err
	}

	// 2. Wire setSvc into apikey.Service (for static apps, set Config.DefaultPrefix / DefaultSecretLength instead)
	akStore, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, err
	}
	akSvc, err := apikey.NewService(apikey.Config{
		Store:       akStore,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Settings:    setSvc,
	})
	if err != nil {
		return nil, nil, err
	}

	// 3. Tenant admins customize prefix and secret length at runtime without invalidating existing keys
	if _, err := setSvc.Update(ctx, tenantAdminAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"acme_live_"`)); err != nil {
		return nil, nil, err
	}
	if _, err := setSvc.Update(ctx, tenantAdminAuthz, apikey.SettingKeySecretLength, json.RawMessage(`48`)); err != nil {
		return nil, nil, err
	}
	return akSvc, setSvc, nil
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

### v0.8.2 Paginated Listing & Filtering (`ListPage` / `ListByCreatorPage`)

:::tip[New in v0.8.2]
`v0.8.2` preserves `List` and `ListByCreator` while adding **`svc.ListPage(ctx, authz, req)`** and **`svc.ListByCreatorPage(ctx, authz, creator, req)`** backed by `Store.ListPage` and tri-dialect composite index migration **`4930001_apikey_list_indexes.sql`** (see ADR21):
:::

- **Keyset cursor & bounded offset**: `apikey.ListRequest` supports `Limit` (default `50`, max `100`), mutually exclusive `Cursor` (opaque `(created_at DESC, id DESC)` keyset token cryptographically bound to the target `ScopeRef`, optional `Creator`, and active filters to reject cross-scope or altered-filter replay) and bounded `Offset` (max `10000`), plus `Status` and `Mode` filters; returned `KeyPage.Items` are always hash-sanitized.

---

## Common Pitfalls

- **❌ Pitfall: Plugging `apiKeySvc` into `identity.Pipeline` without wiring `apiKeySvc.NewAuthorizer(...)`**
  Without composing `svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ..., Restrictions: ...})`, API key requests authenticate as `PrincipalService`, but `baseAuthz` will not check the key's `Permissions` ceiling or authority mode.
- **❌ Pitfall: Expecting issuance-time ceiling alone to revoke `independent_service` keys when the creator loses permissions**
  `AuthorityModeIndependentService` enforces the ceiling at creation/rotation only (intended for standalone service credentials). When keys must immediately lose access upon creator suspension, scope exit, or Allow grant removal, explicitly choose **`AuthorityModeCreatorBound`** with `CreatorAuthority`.
- **❌ Pitfall: Sending both `Authorization: Bearer ...` and `X-API-Key: ...` in the same request**
  `transport.OneCredential` fails closed with `ErrAmbiguousCredential` (401) rather than guessing which credential was intended.
- **❌ Pitfall: Logging plaintext secrets or trying to display them again later**
  `APIKey.SecretHash` and `PrevSecretHash` carry `json:"-"`; list UIs display only the non-secret `Prefix` hint (e.g., `pgak_7xK9mPqR` or `acme_live_7xK9mPqR`).

## Attribute actions to the creator

:::tip[New in v0.9.0]
The service principal is the default. With `Config.CreatorAsPrincipal`, `creator_bound` keys use the creator as principal and audit records include `delegated_key_id`. Use `NewAuthorizer` and `policy.Require` to enforce current permissions, the key ceiling and the original scope. Delegated credentials cannot issue or rotate keys.

For SQL audit records, apply `audit.MigrationsFor` and `audit.ChainMigrationsFor` through `4900002_audit_v060.sql` to add `extra_properties` first.
:::

## Next Steps

- Building a developer CLI or desktop client with passwordless Ed25519 authentication? Continue to **[Public-Key Challenge-Response Auth with Out-of-Band Enrollment (`modules/pubkeyauth`)](pubkey-auth.md)**.
