---
title: OIDC External Login (modules/identity/oidc)
sidebar_label: External Login (OIDC Client)
description: Complete guide to installing the isolated modules/identity/oidc sub-module, running migration 4400002, managing KeyRing-encrypted dynamic providers, wiring Auth-Code + PKCE and unbound create/bind HTTP handlers, and syncing IdP group roles.
---

> **Where You Are in the Architecture**: `User clicks Google / Corporate SSO →` **`[ modules/identity/oidc (Auth-Code + PKCE + Dynamic Providers + Group Sync) ]`** `→ modules/identity issues standard Tokens`
>
> **Recommended Prerequisites**: Complete [Persistent KeyRing](../keyring.md) and [Accounts & Login](accounts.md) first.

:::tip[New in v0.3.0]
`modules/identity/oidc` is an **isolated Go sub-module** added in **v0.3.0**, keeping `golang.org/x/oauth2` and `github.com/coreos/go-oidc/v3` out of the root `go.mod` for apps that do not need external SSO.
:::

## Why Avoid Automatic Email-Matching Account Merging?

Many tutorials automatically link an OIDC callback to an existing local account solely because `id_token.email == local_user.email`. That is dangerous: if any IdP skips strict email verification, an attacker can register the victim's email at that IdP and hijack their local account!

`modules/identity/oidc` enforces an explicit two-step **Unbound `create` / `bind` flow**:

```text
1. GET /auth/oidc/{provider}/start
      └─► oidcSvc.BeginAuth(ctx, tenantID, providerID)
          Generates one-time state + nonce + PKCE code_verifier (S256), redirects to IdP

2. GET /auth/oidc/{provider}/callback?state=...&code=...
      └─► oidcSvc.HandleCallback(ctx, tenantID, providerID, state, code, ip, ua)
          ├─ Verifies state/nonce, exchanges code with PKCE verifier, verifies ID Token
          ├─ [Already linked (tenant, provider, sub)]
          │     ➜ Syncs IdP groups to panGOlin roles
          │     ➜ Returns CallbackAuthenticated + standard AuthTokens
          └─ [Unbound]
                ➜ Issues short-lived LinkTicket (Status == CallbackUnbound)
                ├─ User chooses "Create new account"   ➜ POST /auth/oidc/complete-create (CompleteUnboundCreate)
                └─ User chooses "Bind existing account" ➜ logs in first ➜ POST /auth/oidc/complete-bind (CompleteUnboundBind)
```

---

## Step 1: Install the Isolated Sub-Module & Apply Migration (`4400002_identity_oidc.sql`)

```bash
go get github.com/pangolin-framework/pangolin/modules/identity/oidc@v0.10.0
```

Add `oidc.MigrationsFor(dialect.Engine)` right after `4400001_identity.sql`:

```go title="Add OIDC migrations to your cross-3-DB migration runner ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
)

func migrateIdentityWithOIDC(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"identity":      iddb.MigrationsFor(dialect.Engine),
		"identity_oidc": oidc.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4400001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "identity_oidc", Directory: "identity_oidc"},
	})
}
```

---

## Step 2: Wire `oidc.Service` and Register Dynamic Providers

```go title="Assemble OIDC Service and configure a per-tenant dynamic provider ✅"
package main

import (
	"context"
	"database/sql"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupOIDC(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	idSvc *modid.Service,
	enc keyring.EnvelopeEncryptor,
	roleStore policy.GrantStore, // Pass nil if group-to-role sync is not needed
) (*oidc.Service, error) {
	// 1. Create the cross-3-DB OIDC Store
	store, err := oidc.NewDBStore(db, dialect)
	if err != nil {
		return nil, err
	}

	// 2. Create OIDC Service
	svc, err := oidc.NewService(oidc.Config{
		Store:     store,
		Identity:  idSvc,
		Encryptor: enc,       // Automatically seals client_secret via keyring.PurposeOIDCSecret
		RoleStore: roleStore, // Automatically reconciles mapped roles on every OIDC login
	})
	if err != nil {
		return nil, err
	}

	// 3. Example: dynamically configure a provider for tenant "acme" (normally called from an admin settings UI)
	_, err = svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "acme",
		ID:           "google",
		Name:         "Google Workspace",
		IssuerURL:    "https://accounts.google.com",
		ClientID:     "123456.apps.googleusercontent.com",
		ClientSecret: "GOCSPX-your-secret-from-env", // Encrypted at rest; never emitted in JSON responses!
		RedirectURL:  "https://app.example.com/auth/oidc/google/callback",
		Scopes:       []string{"openid", "email", "profile"},
		GroupClaim:   "groups",
		GroupRoleMap: map[string]string{
			"eng-admins": "role-admin", // Maps IdP group "eng-admins" to panGOlin role "role-admin"
		},
		Enabled: true,
	})
	return svc, err
}
```

---

## Step 3: Mount HTTP Handlers for Start, Callback, and Unbound `create` / `bind`

```go title="Mount OIDC start, callback, unbound-create, and unbound-bind HTTP endpoints ✅"
package main

import (
	"encoding/json"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func mountOIDCRoutes(mux *http.ServeMux, oidcSvc *oidc.Service) {
	// 1. Start external login: redirect browser to IdP authorization page
	mux.HandleFunc("GET /auth/oidc/{provider}/start", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		res, err := oidcSvc.BeginAuth(r.Context(), tenantID, r.PathValue("provider"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, res.AuthURL, http.StatusFound)
	})

	// 2. Handle IdP callback: returns Tokens if linked, or LinkTicket if unbound
	mux.HandleFunc("GET /auth/oidc/{provider}/callback", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		state := r.URL.Query().Get("state")
		code := r.URL.Query().Get("code")
		clientIP := r.RemoteAddr
		if ci, ok := transport.ClientFromContext(r.Context()); ok && ci.IP.IsValid() {
			clientIP = ci.IP.String()
		}

		res, err := oidcSvc.HandleCallback(r.Context(), tenantID, r.PathValue("provider"), state, code, clientIP, r.UserAgent())
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(res)
	})

	// 3. Unbound option A: create a fresh account using LinkTicket
	mux.HandleFunc("POST /auth/oidc/complete-create", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenant_id"`
			LinkTicket string `json:"link_ticket"`
			Username   string `json:"username"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		created, err := oidcSvc.CompleteUnboundCreate(r.Context(), req.TenantID, req.LinkTicket, req.Username, r.RemoteAddr, r.UserAgent())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(created)
	})

	// 4. Unbound option B: bind to the CURRENT authenticated account (NEVER trust an account_id from the request body!)
	mux.HandleFunc("POST /auth/oidc/complete-bind", func(w http.ResponseWriter, r *http.Request) {
		b, ok := scope.Current(r.Context())
		if !ok {
			http.Error(w, "login required before binding", http.StatusUnauthorized)
			return
		}
		var req struct {
			LinkTicket string `json:"link_ticket"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		tokens, err := oidcSvc.CompleteUnboundBind(r.Context(), b.Ref.TenantID, req.LinkTicket, b.Principal.ID, r.RemoteAddr, r.UserAgent())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(tokens)
	})
}
```

---

## v0.7.0 Additions: Enterprise Private-Network / Self-Signed CA TLS, Group Allowlist, Pluggable `StateStore` & Linking UX

:::tip[New in v0.7.0]
`v0.7.0` adds tri-dialect migration **`4910002_oidc_enterprise.sql`**, aligns `DBStore` with `persistence/uow`, and fixes `CompleteUnboundCreate` under `RequireApproval` to persist `ExternalLink` before returning `ErrAccountPending` (so subsequent post-approval logins match the link and sync group roles immediately):
:::

- **Private-network IdPs & self-signed CAs**: `Config.AllowPrivateNetworks` (allows RFC1918 / ULA / CGNAT HTTPS while keeping loopback and `169.254.169.254` / `fe80::/10` metadata endpoints blocked), `Config.AllowLoopback` (HTTPS loopback for tests), `ProviderConfig.CAPEM`, `ProviderConfig.InsecureSkipVerify`, and `Config.HTTPClientForProvider`.
- **Enterprise gates & registration modes**: `ProviderConfig.AllowedGroups` (`ErrGroupNotAllowed` when disjoint) and `ProviderConfig.RegistrationMode` (`""` default / `"auto"` / `"approval"` / `"disabled"` returning `ErrRegistrationDisabled`).
- **Pluggable `Config.StateStore`**: Abstracts ephemeral `AuthState` and `LinkTicket` storage (defaulting to the bounded in-memory store) for Redis/DB multi-replica deployments.
- **Link preview & management**: `PeekLinkTicket` (read-only non-secret preview), `CompleteUnboundBindForAccount(ctx, BindRequest)` (rejects impersonation; enforces email match by default), `ListAccountLinks`, and `UnbindAccountLink` (enforces ownership).

## v0.8.0 Hardening: Trust Generations, Config Revision / Incarnation, Instance-Level `LinkID` Fences & Atomic UOW Commits

:::tip[New in v0.8.0]
`v0.8.0` adds tri-dialect migrations **`4920004_oidc_issuer_generation.sql`**, **`4920008_oidc_provider_revision.sql`**, and **`4920009_oidc_link_id.sql`** (paired with `security/policy` migrations `4920005`–`4920006` for origin-scoped role ownership) to close provider-mutation, pending-approval commit, and unbind/rebind ABA races (see ADR17, ADR18, ADR20):
:::

- **Atomic pending-approval creation**: `CompleteUnboundCreate` returns `(CreateResult, error)` (`CreateAuthenticated` / `CreatePendingApproval`), returning `err == nil` for pending accounts so outer `uow.Within` commits `Account` + `ExternalLink` atomically without pre-burning `LinkTicket` before policy checks.
- **Trust generation, config revision & non-reused incarnation**: `ProviderConfig` adds `Generation`, `Revision` (whole-config optimistic concurrency token), and a 128-bit `Incarnation` bound into `AuthState` and `LinkTicket`; live links block provider deletion and in-place `IssuerURL`/`ClientID` edits (use `RotateProviderTrust`), with `Store.CompareAndSwapProvider(ctx, p, expectedRevision)` as the write linearization point.
- **Instance-level `LinkID` fence & shared-transaction `Config.LinkTx`**: Every `ExternalLink` carries an immutable `LinkID` and instance-scoped `RoleOrigin()`. Configure `Config.LinkTx` so callbacks, create/bind, and unbind share one DB transaction across `Store` and `RoleStore`. Whether `RoleStore` is wired (`UpdateLinkSyncedRoles`) or `nil` (`VerifyLink`), login callbacks and unbinds (`DeleteLink`) fence on the exact `(tenant_id, provider_id, provider_generation, external_subject, link_id, account_id)` tuple to block cross-account and same-account ABA races.
- **Exact `IssuerURL` trailing-slash preservation (`v0.8.1`)**: `ProviderConfig.IssuerURL` trims surrounding whitespace only and **preserves trailing `/`** verbatim across storage, callback, and `LinkTicket` checks for exact OpenID Connect Discovery 1.0 §4.3 matching (such as Auth0, Entra ID, or Keycloak trailing-slash issuers).

## v0.8.2 Hardening: Strict OIDC `sub` Validation (No Silent `TrimSpace`)

:::tip[New in v0.8.2]
`v0.8.2` introduces `oidc.ValidateSubject` and `oidc.MaxSubjectLength` (`255` bytes per OpenID Connect Core 1.0 §2) and removes all silent `strings.TrimSpace` mutations on `external_subject` across unbind and `DBStore` paths (see ADR21):
:::

- **Exact byte-for-byte identity & fail-closed rejection**: Callback verification, ticket consumption, `UnbindAccountLink` / `UnbindAccountLinkForGeneration`, and every `DBStore` link method (`GetLink`, `CreateLink`, `VerifyLink`, `UpdateLinkSyncedRoles`, `DeleteLink`) enforce `oidc.ValidateSubject`, rejecting empty strings, `> 255` bytes, invalid UTF-8, leading/trailing whitespace, and any control character (`unicode.IsControl`) with `ErrInvalid` (while allowing interior ASCII spaces and printable UTF-8) so external identifiers are never silently coerced onto another subject.

---

## Common Pitfalls

- **❌ Pitfall: Reading `account_id` from the request body in `POST /auth/oidc/complete-bind`**
  Allowing an unauthenticated caller to pass an arbitrary `account_id` lets anyone bind their Google account to an admin. Always require the user to sign in first and take `b.Principal.ID` strictly from `scope.Current(r.Context())`.
- **❌ Pitfall: Keeping the default in-memory `StateStore` in multi-replica deployments without affinity**
  `BeginAuth` stores short-lived `state` and `LinkTicket` entries in memory by default. Since `v0.7.0`, configure the pluggable **`Config.StateStore`** interface with a shared Redis/DB backing store for multi-replica deployments (or enable brief reverse-proxy session affinity on `/auth/oidc/` if keeping the default in-memory store).
- **❌ Pitfall: Passing an empty `ClientSecret` when updating non-secret provider fields**
  `UpsertProvider` automatically preserves the existing encrypted `ClientSecretEnc` when updating an existing provider with an empty `ClientSecret`. When updating an existing provider, send back the `Revision` and `Incarnation` you read; if another administrator changed it meanwhile (or it was deleted and re-created) the call returns `ErrConflict`, so reload and decide again.

## Next Steps

- Need credentials for cron jobs, CI/CD, or partner webhooks? Continue to **[API Key Auth](api-keys.md)**.
