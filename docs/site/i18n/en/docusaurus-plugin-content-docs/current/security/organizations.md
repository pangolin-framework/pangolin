---
title: Managing Enterprises and Organizations (Organization Governance)
sidebar_label: Organizations
description: Deep dive into the dependencies, membership and lifecycle rules, Ownerless recovery flow, HTTP management routes, and zero-business-change Provider replacement for the optional modules/organization module.
---

> **Where You Are in the Architecture**: `Optional Business Foundation Module` **`[ modules/organization: Authority + contracts.Management + Management HTTP Handler ]`**
>
> **Recommended Prerequisite**: Read [Resource Scopes & Organization Extension](resource-scopes.md) first. If your project only needs simple multi-tenancy (`tenant-only`), **you do not need to install this module at all**.

## Why Does Organization Governance Have So Many Strict State Rules?

In multi-team enterprise applications, organization management disasters almost always happen in "edge states":
- An admin accidentally removes the last Owner of an organization, leaving no one able to administer it (or allowing someone to hijack it arbitrarily).
- Archiving a team that still has unsettled orders, unsent events, or child organizations leaves orphaned data and causes background workers to error endlessly.
- Trying to migrate organization data later from local PostgreSQL to a corporate HR/org directory fails because every business table has foreign keys coupled directly to the old organization tables.

`modules/organization` centralizes all of these governance invariants into a single optional module and exposes a stable management contract through `modules/organization/contracts`.

---

## 1. Wiring `organization.Store` and `OrganizationModule`

`organization.NewStore(StoreOptions)` implements both `organization.Authority` and the public `contracts.Management` contract. Once constructed, pass it directly to `OrganizationModule(store)` from the previous chapter to register both `org.enterprise` and `org.organization`.

During startup assembly, explicitly inject the following 7 dependencies (make sure Tenant projections, the neutral catalog, Audit, Organization, Events, and Idempotency are installed via [Deploying Migrations](../data/migrations.md) beforehand):

| `StoreOptions` Field | Responsibility & Security Boundary |
|---|---|
| `AuthorityPool` / `AuthorityDB` | Use a dedicated read-only login with pgx or a `*sql.DB` and the matching `Dialect`. |
| `Manager` | Choose the UOW manager for your engine and record governance events in the same transaction through the Outbox. |
| `Identity` / `Tenants` | Trusted identity and current Tenant qualification (e.g., `tenancy.Identity` and `tenancy/postgres.Authority`) |
| `Permissions` | Evaluates actions using trusted snapshot roles/revisions and upper-layer restrictions (deny by default) |
| `Effects` | Persists required Audit records and governance Outbox entries in the same UOW (failures must return an error to roll back the transaction) |
| `UseChecker` | Checks whether the target scope still has business data, unfinished events, or unfinished jobs (refuses archival if status cannot be confirmed) |
| `Idempotency` | Configured `idempotency.Store` with result protection and retention window |

**PostgreSQL** — Keep the original Tenant migration source and apply the Organization migrations including `3100005`. Grant a dedicated login only `pangolin_scope_authority`. Keep it separate from App and Worker, without SUPERUSER or BYPASSRLS. It can read membership projections and organization metadata across tenants. Catalog access is limited to `org.enterprise` and `org.organization`. Use a separate account for projection writes.

**SQLite** — With a single writer connection or `_txlock=immediate`, enable WAL and open the same file with `sql.Open("sqlite", "file:org.db?mode=ro")` for a separate `AuthorityDB`. Set the matching `Dialect`, omit `immediate` from the reader and close the pool in the owning module. Increasing writer connections can still cause `SQLITE_BUSY`.

> **Security Configuration**: Connection pools and HTTP servers are always owned and closed by the module that injects them; `PrivateSchema` may only come from trusted startup configuration and must never be accepted from external request DTOs.

---

## 2. Core Business Rules and Lifecycle State Machine

```text
Create (Active) ◀──▶ Suspend ──▶ Archive (Tombstone, irreversible!)
      │
      └── If the last active Owner is revoked at the Tenant layer ──▶ Ownerless (Persistently disabled)
                                                                       └─ Can only be recovered via Recover by a principal with tenant.scope.recover!
```

### 5 Essential Governance Rules

1. **Optimistic Locking and Idempotency**: All mutations must supply a full `Target`, `ExpectedVersion > 0`, and a non-empty `IdempotencyKey`. Paginated queries use `Limit` between `1–100` and paginate via the returned `cursor`.
2. **Multi-Organization Membership and Permission Isolation**: A single User may belong to multiple Organizations with independent roles in each. An Enterprise Owner's governance privileges do **not** automatically include content access to child Organizations; to become a content member, an explicit, audited `JoinAsOwner` operation must be executed.
3. **Transfer Does Not Change Business Owners**: Transferring an Organization from one Enterprise to another (or detaching it to standalone) requires permissions for transferring out, source detach, and target attach. After transfer, the Organization ID and the owner of all its business data remain unchanged.
4. **Ownerless Protection and Recovery**: Standard management APIs forbid removing the last active Owner. However, if that Owner is revoked at the outer Tenant layer, the organization automatically transitions into a persistently disabled **Ownerless** state. Restoring Tenant membership, calling `Resume`, or calling `JoinAsOwner` alone will **not** unlock it—an administrator with `tenant.scope.recover` must execute `Recover` to assign a new Owner. `Archived` organizations are permanent tombstones and cannot be recovered.
5. **No Cascade Deletes and Explicit HTTP Status Codes**: Scopes that still have child Organizations, business data, or unfinished events/jobs **cannot be archived** (no `CASCADE DELETE` is provided). Version conflicts, last-Owner protection, and non-empty archive attempts consistently return **409**; non-existent or cross-tenant queries consistently return **404** (without leaking whether an ID exists in another tenant).

---

## 3. Mounting the Built-in Management HTTP Handler

Register `modules/organization/transport/http.NewHandler(Options)` only in `organization-enabled` applications (passing `Store`, `Manager`, `Timeout`, `MaxBodyBytes`, `Authenticate`, `ResolveTenant`, `ResolveScope`, `Authorize`, and optional `Rejected`):

| Functional Area | HTTP Routes |
|---|---|
| Create Organization / Enterprise | `POST /enterprises`, `POST /organizations` |
| Paginated Directory Queries | `GET /organizations?limit=20`, `GET /enterprises/{id}/organizations?limit=20` |
| Membership and Role Management | `PUT` / `DELETE /organizations/{id}/memberships`, `PUT /enterprises/{id}/roles` |
| Transfer and Explicit Join | `PUT /organizations/{id}/enterprise`, `POST /organizations/{id}/join-as-owner` |
| Lifecycle Control | `POST /scopes/{kind}/{id}/{suspend,resume,archive,recover}` |

- All write requests must include the `Idempotency-Key` header; update JSON payloads must include `expected_version`.
- The Principal format for membership and recovery operations is `{"id": "alice", "kind": "user"}`.
- Tenant and target are always determined from the trusted Binding/route; DTOs reject unknown fields or self-reported owners.

---

## 4. Safely Replacing the Organization Persistence Provider (Zero Business Code Changes)

When you later need to replace the underlying organization storage implementation (while preserving existing Scope IDs, memberships, states, and public contracts), follow this standard procedure:

1. Stop HTTP API ingestion and Worker claiming, then allow in-flight work to drain.
2. Call `Export` through an entrypoint with `tenant.organization.export` permission to capture a consistent **Bundle v1** snapshot (containing IDs, parent links, memberships, roles, states, revisions, grants, restrictions, owners, and catalog).
3. Prepare an empty private schema on the replacement Store, execute `Import` with `tenant.organization.import` permission (atomically importing data and required Effects while verifying exact alignment with the existing neutral `resource_scopes` catalog), and run a full `Reconcile`.
4. The replacement schema must preserve Tenant qualification hooks as well as ownerless/revision contracts; existing events and jobs retain their full owner and execute under the new Provider's current authorization.
5. **No Direct Downgrade**: As long as the database still contains non-Tenant business data or unfinished work, you cannot remove the organization module to downgrade back to `tenant-only`—startup Inventory checks will block startup immediately.

## Next Steps

Head to **[HTTP Request Pipeline & Endpoints](http-and-audit.md)** and **[Audit Logging & Hash Chain](../platform/audit-logging.md)** to learn how to standardize the entire security pipeline across every HTTP API and record non-repudiable audit logs.
