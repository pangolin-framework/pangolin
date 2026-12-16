---
title: Permission Definitions, Roles, 4-Layer Grants, and Multi-Origin Sync
sidebar_label: Definitions, Roles & Grants
description: Declare permission hierarchies and scope restrictions with DefinitionBuilder, catch typos statically with tools/archguard, manage custom roles and 4-layer grants, and isolate external IdP role assignments via Origin.
---

> **Where You Are in the Architecture**: `Composition Root & Module Declarations →` **`[ policy.Registry + GrantStore + GrantAuthorizer + scope.Registry ]`**
>
> **Recommended Prerequisite**: Read [Permissions and Authorization Overview](../authorization.mdx) first.

---

## 1. Declaring Permissions and Hierarchies with `DefinitionProvider`

In panGOlin, permission codes are not ad-hoc magic strings. Each business module declares its permissions through `policy.DefinitionProvider` during startup composition, and `policy.NewRegistry` seals them into an **immutable `*policy.Registry`**.

`DefinitionBuilder.Build()` validates all structural invariants before serving any traffic:
- **Required fields & uniqueness**: `Code` and `Group` must be non-empty; duplicate permission codes or conflicting group metadata fail with `ErrConflict`.
- **Hierarchy & cycle detection**: If `Parent` is specified, the parent permission must exist (`ErrUndefinedPermission`), and self-references or dependency cycles fail with `ErrInvalid`.
- **Strictly narrowing `AllowedScopeKinds`**: When a parent declares `AllowedScopeKinds` (e.g., `["tenant", "org.organization"]`), every child **must** specify a non-empty subset of its parent's allowed scope kinds; omitting it or widening beyond the parent fails `Build()`.

| Built-in Management Constant | Permission String | Purpose |
|---|---|---|
| `policy.PermissionPermissionsRead` | `"permissions.read"` | Inspect permission definitions, roles, assignments, and grants |
| `policy.PermissionPermissionsManage` | `"permissions.manage"` | Create/update/delete custom roles, assign roles, and update grants (child of `permissions.read`) |

Register both built-in groups and codes by passing `policy.DefinitionProviderFunc(policy.RegisterManagementPermissions)` to `policy.NewRegistry`.

### Catching Typoed Permission Strings Statically with `tools/archguard`

Pass `reg.Codes()` to `archguard.Config.DefinedPermissions` in your `archguard_test.go` (see [Architecture Guardrails Reference](../../reference/archguard-and-anti-patterns.md)). `go test` statically scans every `policy.Require` and `.Authorize` call and fails immediately with `PERMISSION_UNDEFINED` if someone writes `"book.write"` instead of `"books.write"` (use `//archguard:allow-dynamic-permission reason=...` only for intentional dynamic checks).

---

## 2. Four-Layer Grants and `GrantAuthorizer`

### Authority Layers (`ProviderKind`) and Keys

Each `policy.Grant` binds a `policy.Decision` (`Allow`, `Deny`, `Abstain`) to `(Scope, Provider, ProviderKey, Permission)`. **Setting `Decision` to `policy.Abstain` deletes the stored grant row.**

| `ProviderKind` | `ProviderKey` Convention | `Scope` Rule | Semantics |
|---|---|---|---|
| `policy.ProviderUser` | Prefer `policy.PrincipalKey(p)` (`"user:<id>"` or `"service:<id>"`; legacy bare user IDs remain compatible) | Must be a valid non-empty `ScopeRef` | Per-user or per-service override (takes precedence over roles, tenant, and system) |
| `policy.ProviderRole` | `role_id` (must exist in the same `ScopeRef`) | Must be a valid non-empty `ScopeRef` | Permissions granted to a custom or static role |
| `policy.ProviderTenant` | `TenantID` (`Manager.SetGrant` normalizes it to the active tenant automatically) | Must be a valid non-empty `ScopeRef` | Scope-wide baseline decision |
| `policy.ProviderSystem` | Literal `"system"` | **Must be empty `scope.ScopeRef{}`** | Global system baseline/kill-switch (managed only via `GrantStore` or host control plane; rejected by tenant `Manager.SetGrant`) |

### The Three Evaluation Interfaces on `GrantAuthorizer`

`*policy.GrantAuthorizer{Store, Registry}` implements three interfaces:
1. **`policy.Authorizer`** (`Authorize(ctx, permission)`): Evaluates the active caller via `scope.Current(ctx)`.
2. **`policy.PrincipalAuthorizer`** (`AuthorizePrincipal(ctx, target, principal, permission)`): Evaluates positive authorization for an explicit `(target, principal)` pair without mutating ambient context identity.
3. **`policy.RestrictionChecker`** (`CheckRestrictions(ctx, target, principal, permission)`): Enforces strictly narrowing restrictions (scope-kind validity and explicit denies across all 4 layers for the permission and its ancestors). It never grants positive access on its own.

### Wiring `GrantAuthorizer` into `scope.Registry` and `policy.Manager`

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func setupAuthorizerAndScopeRegistry(
	store policy.GrantStore,
	authority tenancy.Authority,
) (*policy.Registry, *policy.GrantAuthorizer, *scope.Registry, *policy.Manager, error) {
	// 1. Build the immutable permission registry
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{
				Name:        "books",
				DisplayName: "Book Management",
			}).
				Add(policy.PermissionDefinition{
					Code:              "books.read",
					Group:             "books",
					DisplayName:       "View Books",
					AllowedScopeKinds: []string{"tenant", "org.organization"},
				}).
				Add(policy.PermissionDefinition{
					Code:              "books.write",
					Group:             "books",
					Parent:            "books.read", // Explicit Deny on books.read blocks books.write too
					DisplayName:       "Edit Books",
					AllowedScopeKinds: []string{"org.organization"},
				})
			return nil
		}),
	)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// Verify required codes exist in the registry at startup
	if err := reg.ValidateCodes("books.read", "books.write"); err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. Wire GrantAuthorizer into tenancy.Provider.Permission and scope.Registry
	authz := &policy.GrantAuthorizer{
		Store:    store,
		Registry: reg,
	}
	scopeReg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority: authority,
		Permission: func(ctx context.Context, _ scope.ScopeBinding, permission string) error {
			return authz.Authorize(ctx, permission)
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. Pass scopeReg (instead of nil) when organization governance restrictions apply on scopeReg
	//    so Manager.EffectivePermissions reflects those restrictions accurately.
	mgr, err := policy.NewManager(store, reg, scopeReg)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return reg, authz, scopeReg, mgr, nil
}
```

> **Interpreting `EffectivePermissions(ctx)` (v0.8.5 behavior)**: `mgr.EffectivePermissions(ctx)` returns only registered permission codes applicable to the active `ScopeBinding.Ref.Kind` that pass `policy.Require(ctx, mgr.Authorizer(), code, nil)`. If a tenant blocks `permissions.read`, the effective list returns `200` and omits that code while `ListDefinitions` returns `403`. Any authority/storage failure aborts the entire call fail-closed. Always still check record ownership and resource policies on execution.

---

## 3. Custom Role Lifecycle and Auditing Queries

Every `policy.Role` belongs to a single exact `ScopeRef` and enforces:
- **Case-insensitive unique names per scope**: `CreateRole` and `UpdateRole` enforce scope-level uniqueness on normalized names (`name_norm`).
- **Optimistic locking**: New roles start at `Version = 1`; `UpdateRole` requires `expectedVersion > 0` and returns `policy.ErrConflict` on version mismatch.
- **Static role protection**: Roles marked `IsStatic: true` cannot be renamed or deleted via `DeleteRole` or `DeleteRoleCascade` (`policy.ErrStaticRole`).
- **Safe delete vs. cascade delete**:
  - `DeleteRole`: rejects deletion with `policy.ErrRoleInUse` if any principal holds the role.
  - `DeleteRoleCascade`: atomically deletes all role assignments, role grants, and the role row in one transaction (while still guarding static roles).
- **Case-insensitive lookup & N+1-free queries**:
  - `GetRoleByName(ctx, target, name)`: performs **case-insensitive** lookup within `target`.
  - `RoleHolderCounts(ctx, target)`: returns `map[roleID]int` across all origins in a single aggregated query, eliminating N+1 queries on role listing screens.
  - `RoleHolders(ctx, target, roleID)` and `ListRoleAssignments(ctx, target)`: inspect exact role holders and all assignments (including `Origin`).

---

## 4. Multi-Origin Role Ownership (`Origin`)

In enterprise deployments, a user's roles often come from both manual admin grants and one or more external identity synchronizers (OIDC, SAML, SCIM). Without origin tracking, an OIDC login sync could accidentally wipe out manually granted roles.

Since `v0.8.0`, `policy.RoleAssignment` carries a first-class **`Origin`** field (max `policy.MaxOriginLength = 128` bytes; empty defaults to `policy.OriginManual = "manual"` via `policy.NormalizeOrigin`):
- `AssignRole` and `UnassignRole` operate strictly on `OriginManual`.
- `UnassignRoleByOrigin` removes only the assignment belonging to that specific `origin`.
- `SyncOriginRoles(ctx, target, principal, origin, desiredRoleIDs)` atomically computes a minimal diff for that single `origin` (preserving `AssignedAt` on unchanged assignments and taking stable `role_origin_locks` rows so empty-set concurrent logins never race), leaving `manual` and all other origins untouched.
- `PrincipalRoleIDs(ctx, target, principal)` returns the deduplicated, sorted union across all active origins.

> See [OIDC External Login](../auth-modules/oidc.md) for wiring IdP group claims into `SyncOriginRoles`.

### Complete Example: Roles, 4-Layer Grants, and Multi-Origin Sync

```go
package example

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func manageRolesGrantsAndOrigins(ctx context.Context) error {
	store := policy.NewMemoryGrantStore()
	tenantScope := scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// 1. Create a custom role (starts at Version 1) and update with optimistic locking
	editor, err := store.CreateRole(ctx, policy.Role{
		Scope:       tenantScope,
		ID:          "editor",
		Name:        "Editor",
		Description: "Catalog editor",
	})
	if err != nil {
		return err
	}
	editor, err = store.UpdateRole(ctx, policy.Role{
		Scope:       tenantScope,
		ID:          editor.ID,
		Name:        "Senior Editor",
		Description: "Catalog senior editor",
	}, editor.Version)
	if err != nil {
		return err
	}

	// GetRoleByName is case-insensitive
	if _, err := store.GetRoleByName(ctx, tenantScope, "senior editor"); err != nil {
		return err
	}

	// 2. Create a second role for IdP group sync
	if _, err := store.CreateRole(ctx, policy.Role{
		Scope: tenantScope,
		ID:    "auditor",
		Name:  "Auditor",
	}); err != nil {
		return err
	}

	// 3. Configure 4-layer grants:
	//    - System grant (must use empty ScopeRef{})
	//    - Role grant for editor
	//    - Explicit User Deny for alice on books.delete (overrides all lower Allow grants)
	for _, g := range []policy.Grant{
		{
			Scope:       scope.ScopeRef{},
			Provider:    policy.ProviderSystem,
			ProviderKey: "system",
			Permission:  "books.read",
			Decision:    policy.Allow,
		},
		{
			Scope:       tenantScope,
			Provider:    policy.ProviderRole,
			ProviderKey: editor.ID,
			Permission:  "books.write",
			Decision:    policy.Allow,
		},
		{
			Scope:       tenantScope,
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(alice),
			Permission:  "books.delete",
			Decision:    policy.Deny,
		},
	} {
		if err := store.SetGrant(ctx, g); err != nil {
			return err
		}
	}

	// 4. Assign editor manually (Origin defaults to "manual")
	if err := store.AssignRole(ctx, policy.RoleAssignment{
		Scope:     tenantScope,
		Principal: alice,
		RoleID:    "editor",
	}); err != nil {
		return err
	}

	// 5. Sync OIDC IdP roles: removing "editor" from OIDC later preserves Alice's manual assignment
	idpOrigin := "oidc:okta:sha256:issuerhash:s:alice-sub"
	if err := store.SyncOriginRoles(ctx, tenantScope, alice, idpOrigin, []string{"editor", "auditor"}); err != nil {
		return err
	}
	if err := store.SyncOriginRoles(ctx, tenantScope, alice, idpOrigin, []string{"auditor"}); err != nil {
		return err
	}

	// 6. Query effective union of role IDs and aggregated holder counts (no N+1)
	roleIDs, err := store.PrincipalRoleIDs(ctx, tenantScope, alice)
	if err != nil {
		return err
	}
	counts, err := store.RoleHolderCounts(ctx, tenantScope)
	if err != nil {
		return err
	}
	fmt.Printf("roles=%v counts=%v\n", roleIDs, counts)

	// 7. Remove one origin assignment or cascade-delete an unused role atomically
	if err := store.UnassignRoleByOrigin(ctx, tenantScope, alice, "auditor", idpOrigin); err != nil {
		return err
	}
	return store.DeleteRoleCascade(ctx, tenantScope, "auditor")
}
```

---

## Next Steps

Head to **[Cross-3-DB Persistence, RLS & Management HTTP API](storage-and-http.md)** to persist permissions across PostgreSQL, MySQL 8.4, and SQLite and mount the admin HTTP endpoints.
