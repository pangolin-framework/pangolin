---
title: Cross-3-DB Persistence, RLS, and Management HTTP API
sidebar_label: Persistence & Admin API
description: Persist roles and grants across PostgreSQL, MySQL 8.4, and SQLite with security/policy/database, understand standalone FORCE RLS transactions, and mount the security/policy/http admin endpoints.
---

> **Where You Are in the Architecture**: `Persistence & Admin Transport →` **`[ security/policy/database (3-DB + FORCE RLS) + policy.Manager + security/policy/http ]`**
>
> **Recommended Prerequisite**: Read [Definitions, Roles, 4-Layer Grants & Multi-Origin Sync](definitions-and-grants.md) and [Database Migrations](../../data/migrations.md) first.

---

## 1. Cross-Database Persistence (`security/policy/database`)

`security/policy/database` (`policydb`) implements `policy.GrantStore` in a dialect-neutral way via `persistence/database.Dialect`, delivering identical semantics across **PostgreSQL 18.7, MySQL 8.4, and SQLite**.

### Embedded Migrations and Schema Overview

Retrieve the SQL migrations for your target engine via `policydb.MigrationsFor(engine)` (see [Database Migrations](../../data/migrations.md)):

| Migration | Tables / Policies (`pangolin_security`) | Purpose & Upgrade Notes |
|---|---|---|
| `4300001_permissions.sql` | `roles`, `role_assignments`, `permission_grants` | Primary keys, case-insensitive `name_norm` index, lookup indexes, and grants to `pangolin_app` / `pangolin_worker` |
| `4800025_permissions_v051.sql` | PostgreSQL RLS policies | Enables `FORCE ROW LEVEL SECURITY` on all 3 tables: tenant isolation plus `permission_grants_system_read` for reading `system` grants, and deployment/`pangolin_host` policies |
| `4920005_policy_role_assignment_origin.sql` | `role_assignments.origin` & composite PK | `v0.8.0` adds `origin` (default `'manual'`); `legacy_role_origins` / `origin_upgrade_guard` ensure existing multi-origin assignments are explicitly reconciled before upgrading |
| `4920006_policy_origin_lock.sql` | `role_origin_locks` (with `FORCE RLS`) | Serializes concurrent `SyncOriginRoles` calls even before an origin has any existing assignment rows |

### In-UOW vs. Standalone Execution (`withExec` + PostgreSQL `FORCE RLS`)

Every method on `policydb.Store` routes through `withExec`, automatically adapting to whether the caller already owns a Unit of Work:

1. **Inside an active UOW** (for example `application.Runner` with `AuthzTimingInUOW`, or inside `UnitOfWorkManager.Within`):
   Resolves `database.Current(ctx)` and executes inside the caller's transaction and RLS settings. Calling a mutating method inside a read-only UOW fails closed; a failed `SyncOriginRoles` inside a UOW marks the UOW rollback-only.
2. **Outside a UOW** (for example HTTP entry authorization checks before `Within`, or standalone `policy.Manager` / `policy/http`):
   - **PostgreSQL with a trusted `scope.Current(ctx)`**: Opens a short store-owned transaction (`ReadOnly: true` for reads, read-write for writes) and binds transaction-local `app.tenant_id`, `app.scope_kind`, and `app.scope_id` from the trusted binding (never from request parameters) so `FORCE RLS` enforces exact tenant visibility.
   - **PostgreSQL without `scope.Current(ctx)`**: Applies no RLS session variables—`pangolin_app` / `pangolin_worker` roles see and write zero tenant rows (fail-closed), while privileged deployment roles follow their explicit policies.
   - **Atomic standalone writes across all 3 engines**: Standalone mutations execute in one store-owned transaction on PostgreSQL, MySQL, and SQLite and never fall back to pool autocommit.

---

## 2. Configuring `policy.Manager` and Its Guardrails

`policy.Manager` is the authorized application port for managing roles, assignments, and grants within the caller's active `scope.Current(ctx)`:

```go
mgr, err := policy.NewManager(
	store,
	reg,
	scopeRegistry, // Pass nil to use the default &policy.GrantAuthorizer{Store: store, Registry: reg}
	policy.WithPermissionCodes("app.acl.read", "app.acl.manage"), // Optional: override permissions.read / permissions.manage
)
```

Keep three guardrails in mind when configuring `policy.Manager`:
1. **The 3rd parameter is `authorizer policy.Authorizer`**: Pass your `scope.Registry` when organization governance restrictions are active so `EffectivePermissions` and management checks enforce them consistently.
2. **`SetGrant` rejects `ProviderSystem` (`scope.ErrDenied`)**: System-level grants belong to host/control-plane administration, never tenant admin APIs.
3. **Automatic scope normalization & validation**: `SetGrant` forces `providerKey` to `b.Ref.TenantID` for `ProviderTenant`, verifies role existence in the current scope for `ProviderRole`, and checks `reg.ValidateForScope(permission, b.Ref.Kind)`.

---

## 3. Mounting the Management HTTP API (`security/policy/http`)

`security/policy/http` serves bounded JSON endpoints automatically wrapped with `transport.AdminSecurityHeadersConfig()` (`Cache-Control: no-store`, strict CSP, `nosniff`), `DisallowUnknownFields`, trailing-token rejection, a `MaxBodyBytes` cap (64 KiB default), and fail-closed `scope.Current(ctx)` enforcement.

### Route Reference (10 Endpoints)

| Method & Route | Required Permission | Request Body / Query | Success Response |
|---|---|---|---|
| `GET /permissions/definitions` | `permissions.read` (per Manager) | — | `200` `{"groups": [...], "definitions": [...]}` |
| `GET /permissions/effective` | Filtered per permission in active scope | — | `200` `{"permissions": ["..."]}` |
| `GET /permissions/grants` | `permissions.read` (per Manager) | Query: `?provider=&provider_key=` | `200` `{"grants": [...]}` |
| `PUT /permissions/grants` | `permissions.manage` | `{"provider":"role","provider_key":"editor","permission":"books.write","decision":"allow"}` | `200` `{"status":"ok"}` |
| `GET /roles` | `permissions.read` (per Manager) | — | `200` `{"roles": [...]}` |
| `POST /roles` | `permissions.manage` | `{"id":"editor","name":"Editor","description":"..."}` | `201` created `policy.Role` |
| `PUT /roles/{id}` | `permissions.manage` | `{"name":"...","description":"...","expected_version":1}` | `200` updated `policy.Role` |
| `DELETE /roles/{id}` | Manager `managePerm` | — | `200` `{"status":"deleted"}` |
| `POST /roles/{id}/assignments` | `permissions.manage` | `{"principal":{"id":"alice","kind":"user"}}` | `200` `{"status":"assigned"}` |
| `DELETE /roles/{id}/assignments` | `permissions.manage` | `{"principal":{"id":"alice","kind":"user"}}` | `200` `{"status":"unassigned"}` |

> **Note on custom permission codes with `policyhttp.NewHandler`**: `policyhttp.NewHandler` checks `policy.PermissionPermissionsManage` before delegating mutating routes to `Manager` (except `DELETE /roles/{id}`, which delegates directly to `Manager.DeleteRole`). Keep the default `permissions.manage` code or wrap custom routes if you override management codes via `WithPermissionCodes`.

### Error Sentinel to HTTP Status Mapping

| Error Sentinel | HTTP Status | JSON `code` | Typical Cause |
|---|---|---|---|
| `identity.ErrUnauthenticated` / `ErrChallengeRequired` / `ErrPending` | `401` | Sentinel code string | Unauthenticated or incomplete login |
| `scope.ErrDenied` | `403` | `"PERMISSION_DENIED"` | Missing `ScopeBinding`, missing permission, or `ProviderSystem` attempt |
| `scope.ErrAuthorityUnavailable` | `503` | `"SCOPE_AUTHORITY_UNAVAILABLE"` | Membership authority source unavailable |
| `transport.ErrBodyTooLarge` | `413` | `"HTTP_BODY_TOO_LARGE"` | Body exceeds `MaxBodyBytes` (64 KiB default) |
| `policy.ErrInvalid` / `policy.ErrUndefinedPermission` | `400` | `"POLICY_INVALID"` / `"POLICY_UNDEFINED_PERMISSION"` | Malformed JSON, unknown fields, invalid provider/decision, or undeclared permission |
| `policy.ErrNotFound` | `404` | `"POLICY_NOT_FOUND"` | Target role does not exist in active scope |
| `policy.ErrConflict` / `ErrRoleInUse` / `ErrStaticRole` | `409` | `"POLICY_CONFLICT"` / `"POLICY_ROLE_IN_USE"` / `"POLICY_STATIC_ROLE"` | Duplicate ID/name, version mismatch, assigned role delete, or static role edit/delete |

### Complete Assembly Example: Persistent Store, Manager, and Admin HTTP Handler

```go
package example

import (
	"context"
	"database/sql"
	"net/http"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
)

func setupPersistentPermissionsHTTP(
	db *sql.DB,
	dialect dbport.Dialect,
	scopeAuthorizer policy.Authorizer,
	resolveRequest func(*http.Request) (context.Context, error),
) (*policy.Registry, *policy.Manager, http.Handler, error) {
	// 1. Declare permission definitions (including built-in permissions.read / permissions.manage)
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "books", DisplayName: "Book Management"}).
				Add(policy.PermissionDefinition{
					Code:              "books.read",
					Group:             "books",
					DisplayName:       "View Books",
					AllowedScopeKinds: []string{"tenant", "org.organization"},
				}).
				Add(policy.PermissionDefinition{
					Code:              "books.write",
					Group:             "books",
					Parent:            "books.read",
					DisplayName:       "Edit Books",
					AllowedScopeKinds: []string{"org.organization"},
				})
			return nil
		}),
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. Obtain engine-specific embedded SQL migrations (pass to persistence/migration during deployment)
	_ = policydb.MigrationsFor(dialect.Effective().Engine)

	// 3. Create the cross-3-DB persistent GrantStore
	store, err := policydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. Create the Manager (pass *scope.Registry as scopeAuthorizer when applicable, or nil)
	mgr, err := policy.NewManager(store, reg, scopeAuthorizer)
	if err != nil {
		return nil, nil, nil, err
	}

	// 5. Mount the admin HTTP handler (supply ResolveContext for standalone mounting)
	handler, err := policyhttp.NewHandler(policyhttp.Options{
		Manager:        mgr,
		MaxBodyBytes:   64 << 10,
		ResolveContext: resolveRequest,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return reg, mgr, handler, nil
}
```

> **Lifecycle Ownership**: Your composition root owns opening and closing `*sql.DB`. `policydb.Store`, `policy.Manager`, and `policyhttp.Handler` run no background goroutines.

---

## Next Steps

- Continue to **[HTTP Request Pipeline & Endpoints](../http-and-audit.md)** and **[Audit Logging & Hash Chain](../../platform/audit-logging.md)** to wire authentication, authorization, transactions, and security rejection logs into your business endpoints.
- Continue to **[Reverse-Proxy Trust & Security Headers](../http-hardening.md)** for response headers, CORS, and cookie CSRF protection.
