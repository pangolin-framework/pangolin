---
title: Resource Scopes and Organization Extension
sidebar_label: Resource Scopes
description: Understand the exact-owner isolation model of ScopeRef (TenantID, Kind, ID) and how to compose the optional modules/organization module on demand through neutral ports.
---

> **Where You Are in the Architecture**: `Tenant (Outermost Customer Boundary) →` **`[ ScopeRef = (TenantID, Kind, ID) Exact Resource Owner ]`** `→ UOW + Repository + RLS`
>
> **Recommended Prerequisite**: Read [Multi-Tenancy & Data Isolation](multi-tenancy.md) and [Authorization and Resource Policies](authorization.mdx) first.

## Why Do We Need "Resource Scopes" Beyond Tenants?

Many B2B SaaS products need finer-grained isolation inside a single customer (Tenant): for example, a conglomerate (Enterprise) may have multiple independent subsidiaries (Organizations), each allowed to access only its own business data without mixing across entities.

At the same time, **not every project needs an organizational hierarchy**! Hardcoding Organizations into the framework core would saddle simple `tenant-only` applications with unused tables and fake organizations.

panGOlin solves this with a **neutral `ScopeRef` model + optional `modules/organization` module**:
- **The framework core (UOW, Repository, Events, Jobs) only knows the neutral `security/scope.ScopeRef`** and never `import`s organization implementations.
- **`ScopeRef = (TenantID, Kind, ID)`** precisely identifies a "single data owner":

| Scope `Kind` | What `ID` Represents | Accessible Business Data Scope |
|---|---|---|
| `tenant` | Equal to `TenantID` | Only data owned directly by that Tenant |
| `org.enterprise` | Stable Enterprise UUID | Only data owned directly by that Enterprise |
| `org.organization` | Stable Organization UUID | Only data owned directly by that Organization |

### Exact-Owner Isolation (The Most Commonly Misunderstood Rule!)

```text
Tenant A
 ├── Tenant A's own data              ◀── Accessible only to tenant/A
 ├── Enterprise E1's data             ◀── Accessible only to org.enterprise/E1 (❌ Cannot automatically read Org 1/2 data!)
 │     ├── Organization 1's data      ◀── Accessible only to org.organization/Org1
 │     └── Organization 2's data      ◀── Accessible only to org.organization/Org2
 └── Standalone Organization 3's data ◀── Accessible only to org.organization/Org3 (no parent Enterprise)
```

- **A parent layer is never the union of child data**: Enterprise governance roles do not automatically see business data belonging to child Organizations.
- **No switching owners within a UOW**: Even if a user belongs to both Org 1 and Org 2, accessing data from each requires separate authorized top-level operations—you cannot silently switch scopes inside the same UOW.

---

## 1. Choosing Between the Two Assembly Modes

1. **`tenant-only` (Default, Simplest)**: No fake Organizations needed—just use the Tenant Resolver from the [Multi-Tenancy Guide](multi-tenancy.md).
2. **`organization-enabled` (Multi-Tier Organizations)**: Mount `modules/organization` alongside a ScopeAware schema and register all three Kinds via `scope.NewRegistry(identity, providers...)`.
   - Each Kind may have only one Provider across the system (duplicate registration fails before startup).
   - `Bind` verifies the authenticated identity, Tenant, Provider-returned Scope, and revision; **unregistered Kinds always return `SCOPE_KIND_UNSUPPORTED` and never silently fall back to `tenant`**.

---

## 2. Wiring the Optional Organization Module: `setup/organization.go`

`modules/organization` encapsulates Enterprise, Organization, Membership, and governance capabilities inside a single optional module. Below is a ready-to-compile `setup/organization.go` for your application:

```go
package setup

import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/security/authn"
)

// OrganizationModule constructs the optional organization governance module.
// authority must be explicitly injected at startup with a trusted current data source (e.g., organization.NewStore).
// The module itself registers the org.enterprise and org.organization Scope Kinds.
func OrganizationModule(authority organization.Authority) (module.Module, error) {
	return organization.NewModule(authn.Identity, authority)
}
```

### Pre-Startup Capability Gate: `RequiredScopeKinds`

If one of your business modules (such as `billing`) must operate under the `org.organization` scope, declare `RequiredScopeKinds` on that module. The Host checks `scope.Registry` before calling `Start` on any module—if the assembly forgot to mount the organization module, the application refuses to reach `Ready` instead of crashing when requests arrive in production.

---

## 3. Repository and Schema Must Switch Together

Pay close attention: **you cannot simply pass an `org.organization` ID into a TenantOnly Repository!**

- **TenantOnly Mode**: Use standard Repositories that only verify `tenant` bindings (such as `NewBooks` in the default Bookstore example).
- **ScopeAware Mode**:
  - Business tables must include full `(tenant_id, owner_scope_kind, owner_scope_id)` columns, define composite unique keys and foreign keys containing the full owner, and reference the neutral `resource_scopes` catalog (**never couple directly to private tables of the organization module**, preserving the ability to swap organization Providers later).
  - Pair them with ScopeAware Repositories and services (such as `ScopedRepository` + `NewScopedBooks` in the Bookstore example) so both SQL and PostgreSQL RLS match all three owner columns.
  - The schema is installed via [Deploying Database Migrations](../data/migrations.md), and the API runs compatibility and full Scope Inventory checks before startup.

---

## 4. New Top-Level UOWs and Revocation Protection

Before opening **every new top-level UOW**, the framework re-verifies the current `revision` against the authoritative source:
- If an admin removes a user from the organization after `Bind` was obtained but before entering the UOW, UOW admission rejects the request immediately.
- Short UOWs that have already passed admission complete under that snapshot; both `Required` and `RequiresNew` preserve the parent binding and deadline.

## Next Steps

Need full organization creation, membership management, transfers, Ownerless recovery, and Provider replacement? Continue to **[Managing Enterprises and Organizations](organizations.md)**.


---

## Custom & Parallel DAG Scope Hierarchy SPI

`v0.10.0` opens multi-module, multi-parent (Diamond DAG) scope hierarchy registration in `security/scope`:

- **`RegistryBuilder` & `KindRegistration`**: Validates acyclicity, `MaxScopeDepth = 8`, and distinct parallel priorities (`ErrAmbiguousPrecedence`) at startup. `GovernanceOnly` blocks positive role cascading while propagating explicit denies; `InheritPermissions` propagates direct user grants and `Inheritable: true` roles.
- **Kahn Topological Priority Linearization (`Ancestry`)**: Guarantees children precede shared ancestors (including `InstancePriority` overrides) while unioning `PositiveReachable` and `HardRestriction`.
- **Conflict Modes & Extensions**: `security/policy.GrantAuthorizer` supports `ParallelDenyWins` (default) and `ParallelPrecedenceOverride`; `DefinitionBuilder.ExtendScopeKinds` lets late-added custom kinds reuse existing permissions.
- **Slug Routing & Opt-In Anonymous Reads**: `transport/http.RouteScopeResolver` resolves mutable slugs to immutable `ScopeRef` values (`400 SCOPE_HINT_CONFLICT` on mismatch). `transport/http.WithAnonymousAllowed` is read-only only and `persistence/uow` hard-blocks anonymous `ReadWrite` transactions.

:::note[`Role.Inheritable` Persistence Status]
`policy.Role.Inheritable` is currently persisted only in `policy.MemoryGrantStore`. The SQL-backed `security/policy/database` store (`pangolin_security.roles`) does not yet include an `inheritable` column. For persistent SQL deployments using `InheritPermissions` edges, configure inheritable roles explicitly via `GrantAuthorizer.InheritableRoles` (keyed by role ID or role name).
:::
