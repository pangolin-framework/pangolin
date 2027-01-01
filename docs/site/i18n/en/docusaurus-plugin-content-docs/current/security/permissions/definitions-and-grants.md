---
title: Permission Definitions, Roles, 4-Layer Grants, and Multi-Origin Sync
sidebar_label: Definitions & Roles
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

## 5. Authorization Architecture Boundaries: Entities, Closed 4-Layer Grants, and Credential Ceilings

### 5.1 Entity Layering and Surrounding Table Boundaries

panGOlin keeps the static permission catalog, runtime grant entities, and membership/governance structures clearly separated:

```text
[Startup Immutable Catalog (In-Memory)]  [Runtime Grant Entities (Schema: pangolin_security)]
  PermissionGroup                        ┌─ roles <--(same-scope FK)-- role_assignments
  PermissionDefinition                   │                                │ (origin + lock table)
       | (validates hierarchy/ScopeKind) │                         role_origin_locks
       v                                 └─ permission_grants (user / role / tenant / system)
  *policy.Registry
       | (optional multi-service snapshot)
       v
  pangolin_definitions.entries (platform/definitions)
```

- **Startup immutable catalog (in-memory)**: `PermissionGroup` and `PermissionDefinition` are sealed into `*policy.Registry` by `DefinitionBuilder.Build()`. They are not stored in the `pangolin_security` runtime tables; multi-service deployments can optionally publish catalog snapshots to `pangolin_definitions.entries` via `platform/definitions`.
- **Runtime authorization entities (schema `pangolin_security`)**: `roles`, `role_assignments` (composite PK includes `origin` with a same-scope FK to `roles`), `role_origin_locks` (stable row-lock table used by `SyncOriginRoles` to serialize concurrent empty-origin syncs), and `permission_grants` (writing `Abstain` deletes the row; `ProviderSystem` requires an empty `ScopeRef{}`). All non-system rows use `ScopeRef = (tenant_id, scope_kind, scope_id)` as their composite key prefix.
- **Orthogonal surrounding tables** (composed through `scope.Registry` and `GrantAuthorizer.Ancestry`, never mixed into grant rows):
  - `pangolin_security.tenant_memberships`: tenant admission and `revision`.
  - `pangolin.resource_scopes`: neutral catalog of scope existence and lifecycle state.
  - Optional `pangolin_organization.*` and `pangolin_scopes.*`: organization governance and declarative hierarchy nodes/memberships.
  - `platform/features` and `platform/settings`: never enter `policy.Rules`; always AND-ed with permissions and never grant access.

### 5.2 Why `ProviderKind` Is a Closed 4-Layer Enum (Not an Open Value-Provider Chain)

Although `permission_grants` uses a polymorphic `(provider, provider_key, permission, decision)` storage layout, `ProviderKind` is intentionally closed to `user`, `role`, `tenant`, and `system` in both Go (`ProviderKind.Valid()`) and SQL (`CHECK` constraints), and evaluated by the fixed pure function `policy.Allowed(Rules)`.

Keeping those four layers closed preserves three security invariants: deny-by-default, explicit-deny precedence, and the guarantee that Features or Settings can never accidentally grant access through a custom plugin. The three real Provider/extension points in panGOlin are:

1. **`policy.DefinitionProvider`**: declares permission codes, groups, parent hierarchies, and `AllowedScopeKinds` at startup.
2. **`scope.ScopeProvider` / `scope.HierarchyProvider`**: adds new isolation dimensions (such as organization, project, or environment). Every scope reuses the same fixed 4-layer grants, while cross-scope propagation is governed by `Ancestry`.
3. **`policy.GrantStore` and `policy.Authorizer`**: swaps storage/caching backends (in-memory, 3-DB SQL, `CachedGrantStore`) or wraps authorization with narrowing decorators.
4. **Dynamic role and rule SPI (`RoleResolver`, `RuleEvaluator` / `BatchRuleEvaluator`, `RoleTemplateStore`)**: while `ProviderKind` stays a closed 4-layer enum, dynamic roles participate in the `role` layer with `instance permission_grants > tenant role_template_grants > system role_template_grants` precedence; `RuleEvaluator` `Deny` acts as an explicit denial and dynamic `Allow` never overrides hard boundaries or local `User Deny` (see [Dynamic & External Authorization](../dynamic-and-external-authorization.md)).

### 5.3 Grant ∩ Credential Ceiling Composition Guide

Credentials (API keys, OAuth/OIDC access tokens) may only **narrow** access and never grant permissions on their own:

`Effective Access = 4-Layer Grant ∩ Credential Ceiling (ScopeConstraint / Authorizer Decorator)`

| Scenario | Recommended Extension Point | Reference |
|---|---|---|
| Adding a new isolation dimension (Org / Project / Env) | Implement `scope.ScopeProvider` or use `security/scope/hierarchy` and reuse the fixed 4-layer grants inside each scope | [Resource Scopes](../resource-scopes.md), [Custom Scope Hierarchy](../custom-scope-hierarchy.md) |
| API key (independent service or creator-bound delegation) | Use `modules/apikey`: `APIKey.Permissions` sets the permission ceiling, `ScopePolicy` narrows target scopes, and `Service.NewAuthorizer` composes evaluation. Independent keys use `PrincipalRef{Kind: "service", ID: "apikey:<id>"}` (reusing `ProviderUser`/`ProviderRole`); `creator_bound` with `CreatorAsPrincipal` attaches `identity.KeyDelegation` enforced by `policy.Require` | [API Keys](../auth-modules/api-keys.md) |
| OIDC service client (`client_credentials`) | `modules/oidcserver` `kind: "service"` clients authenticate as `PrincipalRef{Kind: "service", ID: "<clientID>"}` and are governed directly via `ProviderUser` (`service:<clientID>`) or `ProviderRole` | [OIDC Server](../auth-modules/oidcserver.md) |
| OIDC interactive client / OAuth `scope` narrowing | On the OP side, `oidcserver.OwnerPolicy` pins a client to a single `ScopeRef` and permission. On the resource side, wrap `policy.Authorizer` with a narrowing decorator reading verified token metadata from a package-private `ambient.Var` (see `mcp.OAuthCeilingAuthorizer`) | [MCP Integration](../../ai/mcp.md) |

:::note[Current Implementation Boundary]
`security/identity`'s built-in `KeyDelegation` and `KeyScopeConstraint` are currently restricted to `MethodAPIKey`, and the core JWT verifiers (`security/authn`) do not automatically enforce OAuth `scope` narrowing. For non-MCP REST APIs that require OAuth `scope` ceilings, follow the same pattern as `mcp.OAuthCeilingAuthorizer`: store verified `client_id`/`scopes` in a package-private `ambient.Var` inside a custom `Verifier`, and wrap the inner `policy.Authorizer` with a strictly narrowing decorator.
:::

---

## Next Steps

Head to **[Cross-3-DB Persistence, RLS & Management HTTP API](storage-and-http.md)** to persist permissions across PostgreSQL, MySQL 8.4, and SQLite and mount the admin HTTP endpoints.
