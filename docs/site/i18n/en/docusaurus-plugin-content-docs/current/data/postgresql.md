---
title: PostgreSQL Adapter Assembly
sidebar_label: PostgreSQL
description: Wire pgxpool and the PostgreSQL Adapter at the composition root, and understand RLS, least-privilege DB roles, and native pgx extension boundaries.
---

> **Where You Are in the Architecture**: `Composition Root (composition/database.go)` **`[ Create pgxpool → Wrap as &postgres.Resource{} ]`** `→ Pass to uow.NewManager`
>
> **Recommended Prerequisite**: Complete `books/repository.go` and `NewDatabaseService` from [Neutral Data Access & Database Selection](database.md) first.

PostgreSQL is panGOlin's primary, most feature-complete database (full support for engine-level RLS, read-only transactions, and built-in Organization governance, Audit, Outbox/Inbox, and Jobs Adapters). This page explains how to wire PostgreSQL cleanly at the composition root without letting `pgx` types leak into Application code.

---

## 1. Create `database.Resource` at the Composition Root

The complete file below can be placed in your application's `composition/database.go`. The creator of the connection pool is responsible for calling the returned `cleanup` function during shutdown (after stopping intake, draining, and finishing UOW cleanup):

```go
package composition

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenPostgresResource creates a pgx connection pool at the startup composition layer and returns a neutral database.Resource.
// dsn must come from trusted startup config or a secret service, never dynamically supplied by external requests.
func OpenPostgresResource(ctx context.Context, dsn string) (database.Resource, func(), error) {
	// Step 1: Create pgxpool from startup config (pool size and timeouts can be tuned via DSN or pgxpool.ParseConfig).
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	// Step 2: Ping immediately at startup to verify database reachability; close pool right away on failure to avoid leaks.
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, err
	}
	// Step 3: Return postgres.Resource implementing database.Resource along with the close cleanup function.
	return &postgres.Resource{Pool: pool}, pool.Close, nil
}
```

Pass the returned `database.Resource` directly into `books.NewDatabaseService(resource)` from the previous chapter to complete the full call chain.

---

## 2. Multi-Tenancy & PostgreSQL RLS Defense in Depth

panGOlin applies **"Application SQL Predicates + Database RLS"** dual isolation on PostgreSQL so no single mistake causes cross-tenant data leaks:

```text
When UOW opens a transaction ──▶ Automatically executes transaction-local SET LOCAL (writes current Tenant / ScopeRef)
                                   │
                                   ├── Layer 1: Repository SQL includes full owner WHERE predicates
                                   └── Layer 2: PostgreSQL FORCE RLS Policy checks the same session variables
```

### 3 Non-Negotiable DB Privilege Rules for Production

1. **The application connection role (`app_role`) must NEVER be `SUPERUSER`, a table owner, hold `BYPASSRLS`, or be a member of any role with those privileges (including `NOINHERIT` / `SET ROLE`)**: Otherwise PostgreSQL skips RLS policies altogether, rendering the second layer useless! Call `res.ValidateAppRole(ctx)` (or `postgres.ValidateAppRole(ctx, pool)`, optionally with `postgres.WithOwnedSchemas(...)` and `postgres.WithForceRLSTables(...)`) during startup to enforce fail-closed verification—misconfigured roles abort startup with `postgres.ErrUnsafeRole`.
2. **Enable `ENABLE ROW LEVEL SECURITY` and `FORCE ROW LEVEL SECURITY` on all tenant business tables**.
3. **Verify isolation in practice**: `resource.Capabilities()` only indicates that "PostgreSQL supports the RLS mechanism"—not that your tables have policies installed correctly. After deploying [Migrations](migrations.md), always test with the actual `app_role` that cross-tenant reads and writes are blocked.

> For full role separation and cross-tenant design, see [Multi-Tenancy & Data Isolation](../security/multi-tenancy.md) and [Resource Scopes & Organization Extension](../security/resource-scopes.md).

---

## 3. When Do You Need Native `postgres.Current` and Compact Error Mapping?

- **General business Repositories**: Consistently use the neutral `database.Current(ctx)` or `database.CurrentWithScope(ctx)`.
- **Infrastructure Adapters needing PostgreSQL/pgx-specific features (e.g., `pgx.Batch`, array types, or Postgres-specific commands)**: Call `postgres.CurrentWithScope(ctx, write)` to fetch both the native executor and trusted `scope.ScopeRef` in one step (`write=true` indicates a write intent, which a read-only UOW rejects immediately), and use `postgres.MapError(err)` to map `pgx.ErrNoRows` and unique constraint violations (SQLSTATE `23505`, also checkable via `postgres.IsUniqueViolation(err)`) to neutral `database.ErrNoRows` / `database.ErrConflict` while preserving the original driver cause.
- **Sharing the same UOW Session**: Native `postgres.Current` and neutral `database.Current` operate on the exact same transaction and connection. Therefore, **parallel SQL is forbidden within the same UOW** (do not issue concurrent queries through both entry points); if you need concurrent DB operations across goroutines, open an independent UOW and connection in each goroutine using `RequiresNew` or `uow.Detach`.

---

## 4. Common Pitfalls

- **❌ Forgetting `rows.Close()` or `rows.Err()` after multi-row queries**: Causes UOW to consider the connection still occupied (`ErrBusy`) and block `Commit`; never carry a `Rows` cursor outside the `Within` callback.
- **❌ Calling `pool.Begin()` directly inside a Repository**: Bypassing UOW skips transaction-local RLS setup, prevents participation in `Required` rollbacks, and never triggers Outbox / Local Events.

## Next Steps

- Need to support other databases too? Read **[MySQL Adapter](mysql.md)** and **[SQLite Adapter](sqlite.md)**.
- Ready to manage table schemas? Head to **[Deploying Database Migrations](migrations.md)**.


---

## PostgreSQL RLS Dual-Mode (`enforced | app_only`)

`v0.10.0` adds `database.postgres.rls_mode` (defaulting to `enforced`) for managed cloud PostgreSQL accounts without `CREATEROLE` and incremental Strangler Fig migrations:

- **`enforced` (default)**: Keeps separated roles (`pangolin_app` / `pangolin_worker`), `FORCE ROW LEVEL SECURITY`, and per-transaction `set_config`; `Capabilities().RowLevelSecurity` reports `true`.
- **`app_only` (opt-in)**: Runs migrations and runtime traffic on one non-superuser table owner, skips `set_config` across all stores, reports `Capabilities().RowLevelSecurity = false`, and relies on app-layer enforcement (`uow`, `EntityMeta[T]`, `datafilter`, `archguard`).
- **Unmodified historical `.sql`**: `persistence/migration.WithPostgresRLS(false)` filters RLS/policy/role-grant Goose statements while keeping canonical SHA-256 on the original `.sql` files and recording `rls_posture`. Mismatched `enforced` config on an `app_only` database fails closed at startup.
- **Bidirectional reconciliation**: Use `migration.ReconcilePostgresRLS` or `pangolin migrate reconcile-rls --mode=enforced|app_only [--dsn DSN]`.
