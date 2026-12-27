---
title: Deploying Database Migrations
sidebar_label: Migrations
description: Understand why deployment-time DDL migrations are separated from API startup compatibility checks, and learn to safely manage multi-module schemas with Goose and global locks.
---

> **Where You Are in the Architecture**: `CI/CD Deploy Phase` **`[ Dedicated Deploy Role runs runner.Apply (with Global Lock) ]`** `──▶ API Startup Phase` **`[ Read-Only runner.CheckCompatibility ]`** `──▶ Module.Start`
>
> **Recommended Prerequisite**: Have a PostgreSQL connection ready and understand application [Startup Checks (StartupChecks)](../fundamentals/application-startup.mdx).

## Why Forbid APIs From "Auto-Running Migrations" at Startup?

Many small frameworks like running `ALTER TABLE` automatically when the API starts. In multi-replica and multi-tenant production environments, that practice hides three fatal risks:

1. **Over-privileged accounts**: The API faces external traffic every day; if its DB account holds `CREATE/ALTER/DROP TABLE` privileges, any vulnerability becomes catastrophic—and table owners bypass RLS by default in PostgreSQL!
2. **Multi-replica DDL races**: When Kubernetes launches 5 Pods at once, 5 processes running migrations simultaneously cause deadlocks or corrupt version tables.
3. **Starting with an incompatible schema**: During rolling upgrades when old and new versions run side by side, an API without version-range checks only blows up with SQL errors mid-request.

panGOlin enforces splitting responsibilities into two independent phases:
- **Deployment Process (Migration Role)**: Holds DDL privileges, acquires a PostgreSQL global Session Advisory Lock via `runner.Apply`, and applies SQL migrations serially in module dependency order.
- **API Process (App Role, Least Privilege)**: Never touches DDL; during `StartupChecks` before startup, it only runs `runner.CheckCompatibility` to confirm the current DB schema version falls within the `[minimum, maximum]` range allowed by this API build, refusing to enter `Ready` otherwise.

---

## 1. Built-in Framework Migration Sources

panGOlin modules bundle versioned SQL migrations via Go `embed`. Most files reside under a `migrations` subdirectory (extract with `fs.Sub` first), while `organization.Migrations()` returns a ready-to-use `fs.FS` directly:

| Enabled Framework Feature | Migration Source | Notes |
|---|---|---|
| Local Tenant Eligibility Projection | `tenancy/postgres.Migrations` | `migrations` subdirectory |
| Mandatory Security Audit | `platform/audit.Migrations` | `migrations` subdirectory |
| Neutral Owner Catalog (`resource_scopes`) | `migration.ScopeMigrations` | Required when enabling ScopeAware tables |
| Optional Organization Governance (Enterprise / Organization) | `organization.Migrations()` | **Do NOT load in Tenant-only mode** |
| Reliable Events (Outbox / Inbox) | `events/postgres.Migrations` | `migrations` subdirectory |
| Event Capacity Quota (Bounded Capacity) | `events/postgres.CapacityMigrations` | Subdirectory is **`capacity_migrations`** |
| Command Idempotency | `idempotency.Migrations` | `migrations` subdirectory |
| Persistent Background Jobs | `platform/jobs/postgres.Migrations` | `migrations` subdirectory |

Use `migration.JoinFS` to mount all required features and your own business migrations into their respective directories, then declare inter-module schema dependency order with `migration.ModuleMigrations{Module, Directory, DependsOn}`.

> **Pre-execution Safeguards**: Version numbers must be unique across the entire application, and a depended-on module's version must precede its dependents. Missing dependencies, cycles, duplicate versions, or inverted ordering are all rejected before any DDL runs.

---

## 2. Complete Deployment Program Example: `setup/deployment.go`

The complete file below can be placed in your project's `setup/deployment.go`. Fill in `minimum` and `maximum` according to the schema version range actually compatible with your application release—do not blindly copy numbers from another project:

```go
package setup

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	_ "github.com/jackc/pgx/v5/stdlib" // Registers pgx for standard database/sql (used by Goose)
)

// Deploy is called by CI/CD or a standalone deploy command: acquires the global lock, applies SQL migrations in dependency order, and verifies final compatibility.
// Note: The passed db must use a dedicated deploy role with DDL privileges, and the pool's MaxOpenConns must be >= 2.
func Deploy(
	ctx context.Context,
	db *sql.DB,
	source fs.FS,
	modules []migration.ModuleMigrations,
	minimum, maximum int64,
) error {
	// Step 1: Create PostgreSQL Migration Runner bound to the merged fs.FS and accepted version range [minimum, maximum].
	runner, err := migration.NewPostgres(db, source, minimum, maximum)
	if err != nil {
		return err
	}
	// Step 2: Execute Goose migrations in module dependency order under a global PostgreSQL Session Advisory Lock.
	// If two deployment jobs start concurrently, the second safely queues serially without colliding.
	if err = runner.Apply(ctx, modules); err != nil {
		return err
	}
	// Step 3: Immediately verify the version range after migration to confirm DB state matches this release's expectations.
	return runner.CheckCompatibility(ctx)
}
```

### Execution Notes
- The `*sql.DB` passed to `Deploy` must allow at least **2 connections** (one to hold the global Advisory Lock, one to run Goose DDL), and the caller is responsible for calling `Close()` on exit.
- Even if deployment is canceled mid-way (`ctx` canceled), the Runner releases the lock using an independent bounded cleanup context; if unlock success cannot be confirmed, that connection is discarded so the database releases the Session Lock automatically.

---

## 3. Wiring Compatibility Checks at API Startup

The API process itself **never calls `Apply`**. Instead, it creates a Runner with read-only query privileges and registers `runner.CheckCompatibility` on `app.StartupChecks(...)` (or `runtime.Options.StartupChecks`):
- Checks execute **after the DI container is sealed and before any `Module.Start`**.
- If migrations haven't been run or the schema version is too old/too new, the API fails cleanly at second 0 and refuses to become Ready.

### Extra Check When Swapping Scope Providers or Removing the Organization Module
If your project uses Resource Scopes, startup checks should also use `postgres.ScopeInventory` (via a trusted connection able to read full metadata—**never the RLS-filtered regular app Pool**) to call `registry.CheckInventory`, ensuring no residual records of a removed Scope Kind remain in neutral `resource_scopes`, business tables, unfinished events, or unfinished Jobs.

### v0.8.2 Out-of-Order Framework Backfills & Module Completeness Checks

:::tip[New in v0.8.2]
When framework and product migrations share `pangolin.goose_db_version` using disjoint version ranges (for example, product migrations at `9000001+`), newly added lower-numbered framework migrations (such as `4930001`) are safely applied out-of-order by default (`migration.WithAllowOutOfOrder(true)`) instead of failing below `MAX(version_id)` (see ADR21):
:::

- **Full module completeness check**: Wire `runner.CheckModulesCompatibility(ctx, modules)` (or pass `migration.WithRequiredModules(modules)` so `CheckCompatibility` delegates automatically) to verify every migration file in the registered module DAG has `is_applied = true` and a matching SHA-256 checksum, eliminating `MAX(version_id)` false positives.
- **Strict monotonic or isolated ledgers**: Single-source projects desiring strict monotonic numbering can pass `migration.WithAllowOutOfOrder(false)`, or isolate ledgers via `migration.WithTableNames(versionTable, checksumTable)` and `migration.WithLockKey(key)`.

---

## 4. Safe Steps to Upgrade From Tenant-only to ScopeAware (Organization Isolation)

**Adding modules on MySQL 8.4** — Back up the database and stop affected writers. Update the runner and modules together with default out-of-order execution. `3100000` and `4000000` match Organization and Jobs to existing `utf8mb4_bin` parents. Retry deployment after error 3780 in `3100002`. If a parent mismatch is reported, reconcile the case of `tenant_id` and `enterprise_id` before retrying. Preserve the tables and ledger. `4800017` creates a trigger. When `log_bin=ON` and `log_bin_trust_function_creators=0`, have the DBA verify deployment privileges to avoid error 1419.

If an existing production database already holds business data and needs to upgrade from default Tenant-only to a ScopeAware Schema supporting Enterprise / Organization, follow these steps strictly in order:

1. **Back up and test restore**: Follow [Backup, Restore, and Upgrade Checks](../platform/backup-restore.md) to take a full backup and rehearse restoration into an isolated empty database.
2. **Stop writes and Drain**: Stop API intake and Worker claiming, then finish draining and reconciliation.
3. **Explicitly backfill and atomically replace RLS**:
   - Explicitly backfill existing business rows to `(TenantID, "tenant", TenantID)`.
   - Create composite unique keys and composite foreign keys including the full owner, referencing the neutral `resource_scopes` catalog.
   - **Within a single transaction, drop the old permissive RLS Policy and install the new exact-owner Policy** (if the old Policy remains, PostgreSQL combines multiple permissive policies with `OR`, accidentally widening access!).
4. **Update the application**: Bookstore provides an optional `infrastructure.ScopeUpgrade` sample that upgrades `books` to `scope_books` for use with `ScopedRepository`; older tenant-only API compatibility checks automatically reject the new Schema to prevent mixed-version runs.

---

## Migration Golden Rules

- **Always fix forward (Forward-only)**: Never modify a migration file already applied in production; when fixes are needed, always add a new migration with the next version number.
- **Distinguish multi-namespace backfills from branch conflicts**: `v0.8.2` enables checksum-verified `WithAllowOutOfOrder(true)` by default for framework + product version ranges paired with `CheckModulesCompatibility`; single-source repositories wanting strict monotonic enforcement can pass `migration.WithAllowOutOfOrder(false)`.

## Next Steps

The entire data layer is now wired end to end! Next, move on to the security and multi-tenancy defense lines: start with **[Extensible Login & Authentication](../security/authentication.md)** to connect Tenant, Authorization, Resource Scope, and Reliable Events.
