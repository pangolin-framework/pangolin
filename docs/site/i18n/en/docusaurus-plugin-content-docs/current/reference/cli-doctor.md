---
title: "Environment Diagnostics: pangolin doctor"
sidebar_label: doctor
description: Complete guide to offline static checks with pangolin doctor and live environment checks with pangolin doctor --live, expected output, and troubleshooting.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

```text
pangolin doctor [--live]
```

`doctor` strictly separates offline static checks from live environment checks. Both modes are **strictly read-only, never start Docker Compose automatically, and never echo DSN secrets**.

> **Related Commands**: For database migrations, see **[Database Migrations: `pangolin migrate`](cli-migrate-doctor.md)**. For data seeding, see **[Data Seeding: `pangolin seed`](cli-seed.md)**.
>
> **Working Directory Reminder**: Run every command on this page from the **generated project root directory**.

---

## 1. Offline Diagnostics (Default: `pangolin doctor`)

Runs the following checks in sequence (2-minute timeout cap):

| Output Line | What Is Checked | Common Causes of Failure |
|---|---|---|
| `[PASS] project files` | `pangolin.json` is valid and version-compatible with the CLI; `go.mod` and `modules/registry.go` are regular files | Not in project root, or key project files are missing or converted into symlinks |
| `[PASS] runtime manifest` | `framework/go.mod` exists, and every managed file's SHA-256 in `runtime-manifest.json` matches local `framework/` | Manual edits inside `framework/`, or a corrupted `runtime-manifest.json` |
| `[PASS] go build ./...` | Compiles the entire project with `go build -mod=readonly ./...` and verifies `go.mod` and `go.sum` are byte-identical before and after | Compilation errors, or `go.mod` / `go.sum` not yet tidied |
| `[PASS] archguard check` / `[PASS] archguard` | Runs `pangolin check` (`archguard` AI iron cage, `archguard_test.go` integrity verification, and non-blocking `CheckAuthzDesign` `[ADVISORY]` warnings unless `"strictAuthzDesign": true`) | Guardrail violation, unapproved escape directive, or tampered `archguard_test.go` |
| `[SKIP] database, requires --live` | Explicitly reports that database connectivity checks are skipped in offline mode | — |
| `[SKIP] migrations, requires --live` | Explicitly reports that migration ledger checks are skipped in offline mode | — |

---

## 2. Live Diagnostics (`pangolin doctor --live`)

Runs all offline static checks first, then executes all 5 live checks below (each with a bounded 3–5 second timeout; all checks run to completion and report individual lines):

| Output Line | Live Check Action | Required Env Vars / Prerequisites |
|---|---|---|
| `[PASS] compose state` | Runs `docker compose ps --format json` and confirms the project's `api` service is `running` | Docker Compose stack started via `docker compose up -d` |
| `[PASS] database connection` | Connects with `pgx` and pings the database (5s timeout) | `PANGOLIN_DSN` (least-privilege app role) |
| `[PASS] migration ledger` | Queries `pangolin.goose_db_version` and confirms at least one row with `is_applied = true` | `PANGOLIN_MIGRATION_DSN` |
| `[PASS] API /livez` | `GET <API_URL>/livez` returns HTTP `2xx` (3s timeout) | `PANGOLIN_API_URL` (defaults to `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}`) |
| `[PASS] API /readyz` | `GET <API_URL>/readyz` returns HTTP `2xx` (3s timeout) | Same as above |

When every check passes, the command ends with `[PASS] doctor --live`. If any check fails, it prints the corresponding `[FAIL]` line and exits with `doctor --live completed with failures` (non-zero exit code).

---

## 3. Dual-Environment Diagnostics Example & Expected Output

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
[PASS] archguard check
[PASS] archguard
[PASS] compose state
[PASS] database connection
[PASS] migration ledger
[PASS] API /livez
[PASS] API /readyz
[PASS] doctor --live
```

---

## 4. Common Errors and Troubleshooting

| Error Message | Cause | Remediation |
|---|---|---|
| `[FAIL] runtime manifest: bundled runtime checksum mismatch` | Files under `framework/` were edited manually | Revert edits under `framework/`; never edit the managed runtime directly—use `pangolin upgrade` |
| `[FAIL] compose state: Docker Compose is unavailable or no running project service returned` | Compose stack is not running or `api` container exited | Inspect with `docker compose ps` and `docker compose logs api migrate` |
| `[FAIL] API /readyz: HTTP 503` | API is alive, but DB connectivity or startup compatibility is not ready | Verify PostgreSQL health and that `go run ./cmd/migrate` has completed |

## Next Steps

- Run idempotent seed data across tenants: go to **[Data Seeding: `pangolin seed`](cli-seed.md)**.
- Export the OpenAPI spec: go to **[Spec Export: `pangolin generate openapi`](cli-openapi-upgrade.md)**.
