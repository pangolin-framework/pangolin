---
title: "Migrations & Health Checks: pangolin migrate and pangolin doctor"
description: Complete guide to pangolin migrate create, migrate status, deployment-time go run ./cmd/migrate, offline pangolin doctor, and live pangolin doctor --live checks.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

This page covers the two operational command groups for CLI-generated projects:
1. **Database migration workflow**: `pangolin migrate create`, `go run ./cmd/migrate`, `pangolin migrate status`.
2. **Layered health checks**: `pangolin doctor` (offline static checks) and `pangolin doctor --live` (live environment checks).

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

## 4. Offline and Live Diagnostics: `pangolin doctor` and `pangolin doctor --live`

```text
pangolin doctor [--live]
```

`doctor` strictly separates offline static checks from live environment checks. Both modes are **strictly read-only, never start Docker Compose automatically, and never echo DSN secrets**.

### Offline Diagnostics (Default: `pangolin doctor`)

Runs the following checks in sequence (2-minute timeout cap):

| Output Line | What Is Checked | Common Causes of Failure |
|---|---|---|
| `[PASS] project files` | `pangolin.json` is valid and version-compatible with the CLI; `go.mod` and `modules/registry.go` are regular files | Not in project root, or key project files are missing or converted into symlinks |
| `[PASS] runtime manifest` | `framework/go.mod` exists, and every managed file's SHA-256 in `runtime-manifest.json` matches local `framework/` | Manual edits inside `framework/`, or a corrupted `runtime-manifest.json` |
| `[PASS] go build ./...` | Compiles the entire project with `go build -mod=readonly ./...` and verifies `go.mod` and `go.sum` are byte-identical before and after | Compilation errors, or `go.mod` / `go.sum` not yet tidied |
| `[SKIP] database, requires --live` | Explicitly reports that database connectivity checks are skipped in offline mode | — |
| `[SKIP] migrations, requires --live` | Explicitly reports that migration ledger checks are skipped in offline mode | — |

### Live Diagnostics (`pangolin doctor --live`)

Runs all offline static checks first, then executes all 5 live checks below (each with a bounded 3–5 second timeout; all checks run to completion and report individual lines):

| Output Line | Live Check Action | Required Env Vars / Prerequisites |
|---|---|---|
| `[PASS] compose state` | Runs `docker compose ps --format json` and confirms the project's `api` service is `running` | Docker Compose stack started via `docker compose up -d` |
| `[PASS] database connection` | Connects with `pgx` and pings the database (5s timeout) | `PANGOLIN_DSN` (least-privilege app role) |
| `[PASS] migration ledger` | Queries `pangolin.goose_db_version` and confirms at least one row with `is_applied = true` | `PANGOLIN_MIGRATION_DSN` |
| `[PASS] API /livez` | `GET <API_URL>/livez` returns HTTP `2xx` (3s timeout) | `PANGOLIN_API_URL` (defaults to `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}`) |
| `[PASS] API /readyz` | `GET <API_URL>/readyz` returns HTTP `2xx` (3s timeout) | Same as above |

When every check passes, the command ends with `[PASS] doctor --live`. If any check fails, it prints the corresponding `[FAIL]` line and exits with `doctor --live completed with failures` (non-zero exit code).

### Dual-Environment Diagnostics Example

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. Offline static check (no Docker or DSNs needed)
pangolin doctor

# 2. Live check after starting services
$env:PANGOLIN_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
$env:PANGOLIN_MIGRATION_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
$env:PANGOLIN_API_URL = 'http://127.0.0.1:18281'
pangolin doctor --live

# Clean up demo env vars in the current shell
Remove-Item Env:PANGOLIN_DSN, Env:PANGOLIN_MIGRATION_DSN, Env:PANGOLIN_API_URL
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. Offline static check (no Docker or DSNs needed)
pangolin doctor

# 2. Live check after starting services
PANGOLIN_DSN='postgres://pangolin_app:local-app-only@127.0.0.1:15642/pangolin_m0?sslmode=disable' \
PANGOLIN_MIGRATION_DSN='postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable' \
PANGOLIN_API_URL='http://127.0.0.1:18281' \
  pangolin doctor --live
```

</TabItem>
</Tabs>

### Expected Output (`doctor --live` All Green)

```text
[PASS] project files
[PASS] runtime manifest
[PASS] go build ./...
[PASS] compose state
[PASS] database connection
[PASS] migration ledger
[PASS] API /livez
[PASS] API /readyz
[PASS] doctor --live
```

---

## 5. Running Data Seeders: `pangolin seed`

:::tip[New in v0.2.0]
This section documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

- `--dry-run`: Computes the module DAG topological order from `pangolin.json` and prints the modules and tenants that would run without modifying data.
- `--tenant`: Specifies a single tenant ID or comma-separated list of tenant IDs (defaults to `host`).
- `--module`: Runs seeders for the specified module only.
- Without `--dry-run`, forwards arguments to `go run ./cmd/seed` inside the project (see **[Data Seeding](../../data/seeding/)**).

---

## 6. Common Errors and Troubleshooting

| Error Message | Cause | Remediation |
|---|---|---|
| `registered --module required` | `--module` omitted or module is not listed in `pangolin.json` | Register the module with `pangolin module add` first or verify spelling |
| `PANGOLIN_MIGRATION_DSN required` | `migrate status` run without `PANGOLIN_MIGRATION_DSN` set | Export `PANGOLIN_MIGRATION_DSN` in the current terminal and retry |
| `[FAIL] runtime manifest: bundled runtime checksum mismatch` | Files under `framework/` were edited manually | Revert edits under `framework/`; never edit the managed runtime directly—use `pangolin upgrade` |
| `[FAIL] compose state: Docker Compose is unavailable or no running project service returned` | Compose stack is not running or `api` container exited | Inspect with `docker compose ps` and `docker compose logs api migrate` |
| `[FAIL] API /readyz: HTTP 503` | API is alive, but DB connectivity or startup compatibility is not ready | Verify PostgreSQL health and that `go run ./cmd/migrate` has completed |

## Next Step

Learn how to export OpenAPI specs and safely upgrade the bundled runtime: proceed to **[Specs & Upgrades: `pangolin generate openapi` and `pangolin upgrade`](cli-openapi-upgrade.md)**.
