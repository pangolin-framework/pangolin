---
title: Accounts & Login (modules/identity)
sidebar_label: Accounts & Login
description: Step-by-step guide to wiring panGOlin's modules/identity—database migrations, Argon2id passwords, short-lived KeyRing JWT + stateful sessions, refresh family replay revocation, RFC 6238 TOTP 2FA, audited admin impersonation, and ready-to-mount HTTP endpoints.
---

> **Where You Are in the Architecture**: `HTTP /auth/*, /me/*, /admin/accounts/* →` **`[ modules/identity (Accounts, Sessions, Refresh, TOTP, Impersonation) ]`** `→ security/identity.Pipeline → Business Endpoints`
>
> **Recommended Prerequisites**: Complete [Persistent KeyRing](../keyring.md) (for JWT signing and TOTP encryption) and [Authorization](../authorization.mdx) first.

:::tip[New in v0.3.0]
`modules/identity`, `modules/identity/database`, and `modules/identity/http` are added in **v0.3.0** and support **PostgreSQL, MySQL 8.4, and SQLite**.
:::

## Why Combine Short-Lived JWTs + Stateful Sessions + Refresh Replay Detection?

Purely stateless JWTs suffer from two well-known production gaps: **suspending an account doesn't take effect until the JWT expires**, and **a stolen refresh token can silently keep minting new tokens**. `modules/identity` closes both:

```text
User login (Email/Username + Argon2id password [+ TOTP])
   │
   ├─► Issues short-lived Access JWT (KeyRingJWT with account_revision + session_id)
   │      └─► Every verification runs AccountChecker against current state / revision / session
   │          ➜ Suspend an account, kick a session, or change password -> old JWTs fail immediately!
   │
   ├─► Persists a stateful browser Session (SHA-256 hash only in DB)
   │      └─► List signed-in devices, revoke individual sessions, or kick sibling sessions on password change
   │
   └─► Issues an opaque Refresh Token (grouped under a FamilyID)
          └─► Each refresh atomically marks the old token used and mints a fresh one;
              replaying any used token ➜ immediately revokes the ENTIRE family + session and records a SecurityEvent!
```

---

## Step 1: Apply the Cross-3-DB Migration (`4400001…4930002`) & Register Permissions

Add `iddb.MigrationsFor(dialect.Engine)` to your migration runner and register `modid.RegisterPermissions` (`identity.accounts.read`, `identity.accounts.manage`, `identity.impersonate`) in `policy.NewRegistry`:

```go title="Apply modules/identity migrations and register its permission definitions ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func bootstrapIdentitySchemaAndPerms(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) (*policy.Registry, error) {
	// 1. Apply 4400001…4930002 (selects PostgreSQL / MySQL / SQLite DDL by dialect.Engine)
	sources := migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4400001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
	}); err != nil {
		return nil, err
	}

	// 2. Register modules/identity permissions into the global permission registry
	return policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(modid.RegisterPermissions),
	)
}
```

---

## Step 2: Wire `Store`, `Service`, `identity.Pipeline`, and HTTP Endpoints

```go title="Wire modules/identity into identity.Pipeline and mount HTTP endpoints ✅"
package main

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func wireIdentityModule(
	db *sql.DB,
	dialect dbport.Dialect,
	kr keyring.KeyRing,
	enc keyring.EnvelopeEncryptor,
	authz policy.Authorizer,
	resolveTrustedScope func(*http.Request) (context.Context, error),
) (*modid.Service, *secid.Pipeline, http.Handler, error) {
	// 1. Create the cross-3-DB Identity Store
	store, err := iddb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. Create Identity Service (passwords default to OWASP Argon2id parameters)
	svc, err := modid.NewService(modid.Config{
		Store:           store,
		KeyRing:         kr,
		Encryptor:       enc, // Encrypts per-user TOTP secrets with AES-256-GCM
		Issuer:          "https://auth.example.com",
		Audience:        "my-api",
		Uniqueness:      modid.UniquenessPerTenant, // Use UniquenessGlobal for single-tenant global uniqueness
		RequireApproval: true,                      // Route new signups through a pending approval queue
		AccessTTL:       15 * time.Minute,
		RefreshTTL:      30 * 24 * time.Hour,
		SessionTTL:      7 * 24 * time.Hour,
		ImpersonationAudit: func(ctx context.Context, actor, target scope.PrincipalRef, tenantID, reason string) error {
			// Write a mandatory platform/audit record here; returning an error blocks impersonation!
			return nil
		},
		OnSessionRevoked: func(ctx context.Context, tenantID, accountID, sessionID string) {
			// Optional: disconnect live SignalR sessions in modules/realtime
		},
	})
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. Register both Access JWT and Session verifiers on the unified Pipeline
	//    Pass pipe.AuthenticateCredential to transport.EndpointConfig to protect business APIs.
	pipe, err := secid.NewPipeline(
		svc.AccessTokenVerifier(), // BearerKind (with instant suspension / revision checks)
		svc.SessionVerifier(),     // SessionKind (stateful browser sessions)
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. Mount ready-to-use HTTP endpoints (auto-wrapped with AdminSecurityHeadersConfig: Cache-Control: no-store)
	handler, err := idhttp.NewHandler(idhttp.Options{
		Service:        svc,
		Authorizer:     authz,
		TOTPIssuer:     "MyApp",
		ResolveContext: resolveTrustedScope,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	_ = transport.BearerCredentials()
	return svc, pipe, handler, nil
}
```

---

## How login credentials are saved

:::tip[New in v0.9.0]
Password and external logins sign the JWT before saving the session and its first refresh token together. If the refresh insert fails, the login leaves no session behind. With a writable UOW, wait for the outer commit before returning credentials. Outside a UOW, the SQL store opens one short transaction.

Custom `identity.Store` implementations must implement `CreateSessionWithRefreshToken` so both rows commit or roll back together. Update decorators to intercept this method. No schema change is required.
:::

## Case-sensitive usernames

:::tip[New in v0.9.0]
By default, `Alice` and `alice` identify the same account. With `CaseSensitiveUsername` enabled, they can register separately. If only `Alice` exists, signing in as `alice` fails. Email sign-in stays case-insensitive.
:::

Back up the database and stop every API, worker and other account reader or writer. Use the deployment connection in step 1 to apply the full migration set, including `4930002_identity_username_policy.sql`. New and upgraded databases start in false mode. Keep the constructors in step 2 for that default.

In your application's Go module, put the first function in the deployment tool and the second in startup code. While offline, call `switchOffline(ctx, adminDB, dialect, modid.UniquenessPerTenant, true)` with access to all accounts. Pass `modid.UniquenessGlobal` if you already enforce global uniqueness.

```go
package main

import (
    "context"
    "database/sql"
    "fmt"

    modid "github.com/pangolin-framework/pangolin/modules/identity"
    iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
    dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

func switchOffline(ctx context.Context, admin *sql.DB, d dbport.Dialect,
    scope modid.UniquenessMode, exact bool) (iddb.UsernameCaseReport, error) {
    opts := iddb.UsernameCaseOptions{Uniqueness: scope, CaseSensitiveUsername: exact}
    pre, err := iddb.InspectUsernameCase(ctx, admin, d, opts)
    if err != nil {
        return pre, err
    }
    if !pre.CanApply() {
        return pre, fmt.Errorf("invalid accounts=%d, collision groups=%d",
            pre.Invalid, pre.ConflictGroups)
    }
    return iddb.MigrateUsernameCase(ctx, admin, d, opts, pre.Source)
}

func openIdentity(ctx context.Context, pool *sql.DB, d dbport.Dialect,
    cfg modid.Config) (*modid.Service, error) {
    store, err := iddb.NewStoreWithUsernameCase(ctx, pool, d, cfg.CaseSensitiveUsername)
    if err != nil {
        return nil, err
    }
    cfg.Store = store
    return modid.NewService(cfg)
}
```

A successful switch increments the generation by one. `Updated` counts changed accounts. An unchanged mode keeps the same generation. Verify the data, set `CaseSensitiveUsername: true` in the step 2 configuration on every instance and call `openIdentity`. A mismatch prevents startup. For in-memory tests use `modid.NewMemoryStoreWithUsernameCase(true)`.

Before switching back to false, run `InspectUsernameCase` and resolve case collisions within each uniqueness scope. If `Unknown` is true or an error follows a successful commit, stay offline and verify the generation and all keys on the authoritative database before retrying. Restrict access to `Issues` to operators.

---

## Step 3: Ready-to-Use Endpoints Provided by `idhttp.NewHandler`

| Group | HTTP Routes | Description & Required Permission |
|---|---|---|
| **Public Auth** | `POST /auth/register` | Create an account (`active` or `pending` depending on `RequireApproval`) |
| **Public Auth** | `POST /auth/login` | Email/Username + password (+ optional `totp_code` or `recovery_code`) → returns `access_token`, `refresh_token`, `session_token` |
| **Public Auth** | `POST /auth/refresh` | Atomically rotates Refresh Token; replay triggers full family + session revocation |
| **Self-Service** | `POST /auth/logout`, `GET /me`, `POST /me/password` | Sign out, read profile, change password (`keep_session_id` optionally keeps current device while kicking others) |
| **Self-Service** | `GET /me/sessions`, `DELETE /me/sessions/{id}` | List signed-in devices and revoke individual sessions |
| **TOTP 2FA** | `POST /me/totp/enroll`, `POST /me/totp/confirm`, `DELETE /me/totp` | Issue `otpauth://` QR URI → confirm 6-digit code & receive **8 one-time recovery codes** → disable with password |
| **Admin** | `GET /admin/accounts`, `GET /admin/accounts/pending` | List accounts and pending signup queue (`identity.accounts.read`) |
| **Admin** | `POST /admin/accounts/{id}/{approve,reject,suspend,activate}` | Approve, reject, suspend (immediately invalidates live JWTs/sessions), or reactivate (`identity.accounts.manage`) |
| **Impersonation** | `POST /admin/accounts/{id}/impersonate` | Issue short-lived impersonation JWT with mandatory `reason` (`identity.impersonate`) |
| **Security Events** | `GET /admin/security-events` | Inspect failed logins, refresh replays, suspensions, and impersonation logs (`identity.accounts.read`) |

---

## Step 4: TOTP 2FA and Inspecting Impersonated Callers in Application Code

### A. Enrolling and Confirming TOTP 2FA

Inject a challenge store into `NewHandlerWithMFA`. If `POST /auth/login` returns 202, send the `challenge` and either `code` or `recoveryCode` to `POST /auth/login/mfa`. Only signed-in users can enroll through `/me/totp/enroll` and `/me/totp/confirm`.

```go title="Enroll and confirm RFC 6238 TOTP 2FA ✅"
func totpWorkflow(ctx context.Context, svc *modid.Service, tenantID, accountID, totpCodeFromApp string) ([]string, error) {
	// 1. Generate a pending secret and otpauth:// URI (render as QR code; TOTP is not yet enabled)
	enrollment, err := svc.EnrollTOTP(ctx, tenantID, accountID, "MyApp")
	if err != nil {
		return nil, err
	}
	_ = enrollment.URI // otpauth://totp/MyApp:alice@example.com?secret=...

	// 2. Verify the user's 6-digit authenticator code to activate TOTP and receive 8 one-time recovery codes
	recoveryCodes, err := svc.ConfirmTOTP(ctx, tenantID, accountID, totpCodeFromApp)
	if err != nil {
		return nil, err
	}
	// Display recovery codes ONCE to the user (only SHA-256 hashes are stored in the DB)
	return recoveryCodes, nil
}
```

### B. Distinguishing `Subject` vs. `Actor` During Impersonation

```go title="Inspecting Subject and real Actor inside a downstream handler ✅"
func auditAwareHandler(ctx context.Context) (subjectID string, realActorID string, isImpersonated bool) {
	subject, ok := secid.Identity(ctx)
	if !ok {
		return "", "", false
	}
	// Under impersonation, Actor(ctx) returns the real admin principal;
	// during normal login, Actor(ctx) matches Identity(ctx).
	actor, _ := secid.Actor(ctx)
	return subject.ID, actor.ID, actor.ID != "" && actor.ID != subject.ID
}
```

> **Hard Safety Boundary**: Self-impersonation and chained impersonation are strictly rejected, and any error returned by `ImpersonationAudit` aborts token issuance.

---

## v0.7.0 Additions: Account Lifecycle, Optional Email, Dynamic TTL / Idle Timeout & UOW Alignment

:::tip[New in v0.7.0]
`v0.7.0` adds tri-dialect migration **`4910001_identity_optional_email.sql`** and full `persistence/uow` awareness in `modules/identity/database` (enabling atomic multi-store UOW commits and rollbacks even under SQLite `MaxOpen(1)`):
:::

- **Optional email (`Config.AllowOptionalEmail`)**: Allows username-only local accounts; empty emails store `email_norm = NULL` so multiple email-less accounts coexist in the same tenant, and `EnrollTOTP` falls back to `Username` as the OTP account label.
- **Full account lifecycle**:
  - `UpdateProfile` / `AdminUpdateAccount`: optimistic-locked updates of `DisplayName` and `Email` **without incrementing `Revision`** so active sessions are not kicked.
  - `DeleteAccount` (with `Config.OnAccountDeleted`): rejects impersonated callers and cascades session, refresh-token, and recovery-code cleanup.
  - `ResetPassword` (admin, rejects impersonation), `ResetPasswordSystem` (CLI/bootstrap reset), `RegisterRequest.InitialState`, and `CreateExternalAccountWithOptions`.
- **Dynamic TTL, sliding idle timeout & throttled touch**: `Config.TTLResolver`, `Config.IdleTimeout` (exclusive deadline: sessions are rejected at `now >= LastSeenAt + IdleTimeout`, matching absolute `ExpiresAt`), and `Config.SessionTouchInterval` (default `30s`; invoked only after all built-in verification checks pass and safely skipped inside read-only UOWs — callers adding custom post-verification rejection checks should run inside a `ReadWrite` UOW that rolls back on rejection or verify inside a `ReadOnly` UOW).
- **Custom permission codes (`Config.Permissions`)**: Override default `identity.accounts.*` / `identity.impersonate` codes to fit product namespaces.

---

## Common Pitfalls

- **❌ Pitfall: Trying to enable TOTP without injecting `Config.Encryptor`**
  `EnrollTOTP` seals each user's TOTP secret with AES-256-GCM bound to `(tenantID, accountID)`; omitting `Encryptor` fails closed.
- **❌ Pitfall: Omitting `ResolveContext` (or upstream auth middleware) on `idhttp.Options`**
  `/me/*` and `/admin/*` require a trusted `scope.Current(r.Context())` and return 403 `SCOPE_DENIED` otherwise.
- **❌ Pitfall: Updating passwords via raw SQL without bumping `Revision`**
  Always call `svc.ChangePassword` or `svc.SuspendAccount` so `Revision` increments atomically and existing sessions/refresh tokens are revoked together.

## Import existing accounts offline

:::tip[New in v0.9.0]
Register `identity.accounts.import` with `modules/accountimport.RegisterPermissions`. As a trusted tenant administrator outside a UOW, call `svc.Run(ctx, batch, true)` for a dry run. Use `false` to import IDs, Argon2id PHC strings, roles, grants, SHA-256 key digests and Ed25519 public keys. Each account commits with its credentials. Conflicts skip that group. Check each result and reconcile `commit_unknown` before retrying.
:::

## Next Steps

- Need Google, Microsoft Entra ID, or Okta single sign-on? Continue to **[OIDC External Login](oidc.md)**.
- Need phishing-resistant Passkeys / AAL3 (migration `4970006` and `SessionAuthenticationStore`)? Continue to **[WebAuthn / Passkeys](webauthn.md)**.
- Need enterprise directory provisioning and atomic offboarding (with strict `ActivateAccountSystem` state checks)? Continue to **[SCIM 2.0 Provisioning](scim.md)**.
- Need service-to-service credentials for cron jobs or partners? Continue to **[API Key Auth](api-keys.md)**.
- Need cursor/offset pagination on account listings (`AccountPageStore` / `ListAccountsPage`)? See **[Unified Paging, Keyset SQL & Typed Query DTOs](../../data/paging-and-dto.md)**.
