---
title: "Database Migrations: pangolin migrate"
sidebar_label: migrate
description: Complete guide to pangolin migrate create, deployment-time go run ./cmd/migrate, and pangolin migrate status workflows, flags, and common errors.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

This page covers the database migration workflow for CLI-generated projects: `pangolin migrate create`, `go run ./cmd/migrate`, and `pangolin migrate status`.

> **Related Commands**: Offline and live health checks have moved to **[Environment Diagnostics: `pangolin doctor`](cli-doctor.md)**. Data seeding has moved to **[Data Seeding: `pangolin seed`](cli-seed.md)**.
>
> **Working Directory Reminder**: Run every command on this page from the **generated project root directory**.

---

## 1. Create a Migration File: `pangolin migrate create`

```text
pangolin migrate create NAME --module MODULE
```

| Argument / Flag | Required | Description |
|---|---|---|
| `NAME` | Yes (must precede flags) | Migration description name matching `^[a-z][a-z0-9_]{0,47}$` (cannot be a Go keyword or `main`) |
| `--module` | Yes | A valid module name registered in `pangolin.json` |

### How It Works

- The CLI scans existing `.sql` migration prefixes across all of `modules/` and assigns a globally unique, monotonically increasing sequence number starting above project baseline **`5000000`** (the first user migration is `5000001_<name>.sql`).
- The file is written to `modules/<module>/migrations/<seq>_<name>.sql` using a forward-only Goose template:
  ```sql
  -- +goose Up
  -- Add forward-only SQL, owner constraints, grants and FORCE RLS here.

  -- +goose Down
  SELECT 1;
  ```
- If a file ending with `_<name>.sql` already exists in the same module, the CLI rejects the command (`migration already exists`).

---

## 2. Apply Migrations at Deployment Time: `go run ./cmd/migrate`

> **Critical Security Boundary**: The `pangolin` CLI itself **never** executes DDL against your database, and the generated API only performs a **read-only compatibility check (`CheckCompatibility`)** on startup—it never runs migrations automatically. Always apply schema changes through the generated deployment entrypoint `cmd/migrate`.

`go run ./cmd/migrate` reads `PANGOLIN_MIGRATION_DSN` and runs under a PostgreSQL global session advisory lock in module dependency order:
1. Built-in platform migrations: `tenant`, `audit`, `scope`, `events`, `capacity`, `idempotency`, `bookstore`, and the active profile migrations (including `organization`).
2. All user migrations under `modules/<name>/migrations/*.sql` (ordered by the module dependency graph in `pangolin.json`).
3. Idempotent bounded event-queue quota provisioning (`ProvisionQueues`).
4. If `--seed` is passed, inserts **local disposable-demo-only** sample membership (`alice`) and scope seed data (**never pass `--seed` in production**).

---

## 3. Check Migration Status: `pangolin migrate status`

```text
pangolin migrate status
```

- Connects via `PANGOLIN_MIGRATION_DSN` for a read-only query against `pangolin.goose_db_version`, printing each applied version ordered by `id`:
  ```text
  1000001 applied=true
  ...
  5000000 applied=true
  5000001 applied=true
  ```
- If deployment migrations have never been applied, it returns `migration status unavailable; apply deployment migrations first`.

### Dual-Environment Migration Example

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. Create a new migration skeleton for the catalog module
pangolin migrate create add_catalog --module catalog

# (Edit modules/catalog/migrations/5000001_add_catalog.sql to add tables, grants, and FORCE RLS)

# 2. Apply migrations using a deployment DSN with DDL privileges (optionally add --seed for local demos)
$env:PANGOLIN_MIGRATION_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
go run ./cmd/migrate

# 3. Query the Goose ledger read-only to confirm all versions show applied=true
pangolin migrate status
Remove-Item Env:PANGOLIN_MIGRATION_DSN
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. Create a new migration skeleton for the catalog module
pangolin migrate create add_catalog --module catalog

# (Edit modules/catalog/migrations/5000001_add_catalog.sql to add tables, grants, and FORCE RLS)

# 2. Apply migrations using a deployment DSN with DDL privileges (optionally add --seed for local demos)
export PANGOLIN_MIGRATION_DSN='postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
go run ./cmd/migrate

# 3. Query the Goose ledger read-only to confirm all versions show applied=true
pangolin migrate status
unset PANGOLIN_MIGRATION_DSN
```

</TabItem>
</Tabs>

---

## 4. `pangolin migrate reconcile-rls` & `pangolin check`

- **`pangolin migrate reconcile-rls --mode=enforced|app_only [--dsn DSN]`**: Bidirectionally transitions an existing PostgreSQL database between `enforced` and `app_only` under deployment lock while preserving data and canonical SHA-256 checksums.
- **`pangolin check [--json]`**: Runs the external AI iron-cage gate (`EnforceAppArchitecture`, `EnforceModuleContracts`, `EnforceClockDiscipline`, `EnforceZeroEscapeBudget`, non-blocking `CheckAuthzDesign` advisory unless `"strictAuthzDesign": true`, and `CheckArchguardTestIntegrity`). Also invoked automatically by `pangolin doctor`.

---

## 5. Common Errors and Troubleshooting

| Error Message | Cause | Remediation |
|---|---|---|
| `registered --module required` | `--module` omitted or module is not listed in `pangolin.json` | Register the module with `pangolin module add` first or verify spelling |
| `PANGOLIN_MIGRATION_DSN required` | `migrate status` run without `PANGOLIN_MIGRATION_DSN` set | Export `PANGOLIN_MIGRATION_DSN` in the current terminal and retry |

## Next Steps

- Verify project files and the live environment after migrating: go to **[Environment Diagnostics: `pangolin doctor`](cli-doctor.md)**.
- Run idempotent Module-DAG-ordered data seeders: go to **[Data Seeding: `pangolin seed`](cli-seed.md)**.
- Export the OpenAPI spec: go to **[Spec Export: `pangolin generate openapi`](cli-openapi-upgrade.md)**.
