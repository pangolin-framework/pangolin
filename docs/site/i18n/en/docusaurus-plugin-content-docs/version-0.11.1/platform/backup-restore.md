---
title: Backup, Restore, and Upgrade Checks (Disaster Recovery & Upgrade Runbook)
sidebar_label: Backup & Restore
description: Use native PostgreSQL tools to create verifiable backups, restore into an isolated empty database and verify owners, RLS, and pending work, then safely deploy a compatible release.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Where you are in the architecture**: `Production Operations & Upgrade Guardrail` **`[ Stop Writes & Drain → pg_dump + SHA-256 → Fresh Empty DB pg_restore → Independent Owner/RLS/Queue Verification → Co-versioned Upgrade & Resume ]`**
>
> **Supported environments**: The commands below provide both **Windows PowerShell** and **Linux / macOS (Bash)** versions. Run them on an approved operations host inside a protected working directory.

## Why Doesn't "Running `pg_dump`" Equal "A Restorable Backup"?

For a multi-tenant panGOlin application, restoring a database means more than matching row counts—you must verify the three things most likely to go wrong during disaster recovery:
1. **Are global roles and RLS permissions intact?** `pg_dump` backs up a single database only and **does not include** global PostgreSQL roles (`app`, `worker`, `migrator`). Accidentally using a superuser or table owner as the application account after restore instantly breaks RLS isolation.
2. **Are owners and pending work preserved intact?** The neutral `resource_scopes` catalog, Organization memberships, and unfinished Outbox/Inbox/Jobs records must all retain their original owners.
3. **Are Runtime, CLI, and Schema Profile co-versioned and compatible?** Never point a `tenant-only` API at a database containing organization data.

---

## Pre-Flight Checklist

1. **Record the version baseline**: In the application deployment directory, record the current product version, Framework source commit, Profile (`tenant-only` or `organization`), Migration version, and event Schema version.
2. **Inject connection strings securely**: Set `SOURCE_DSN` for backup and administrative `ADMIN_DSN` for restore (both must be `postgres://` or `postgresql://` URIs). **Never put URIs containing passwords into CLI arguments, documentation, or shell history**; in production, use passwordless URIs paired with a protected `PGPASSFILE` or deployment secret file.
3. **Verify client tool versions**: Confirm local `pg_dump`, `pg_restore`, and `createdb` versions are compatible with the target PostgreSQL server, and abort immediately if any command fails:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pg_dump --version
if ($LASTEXITCODE -ne 0) { throw 'pg_dump --version failed' }
pg_restore --version
if ($LASTEXITCODE -ne 0) { throw 'pg_restore --version failed' }
createdb --version
if ($LASTEXITCODE -ne 0) { throw 'createdb --version failed' }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail
pg_dump --version
pg_restore --version
createdb --version
```

</TabItem>
</Tabs>

4. **Stop writes and Drain first**: Stop incoming writes and Worker claiming via your deployment platform, wait for in-flight HTTP, Job, and event processing to finish, and record the write-stop timestamp. If NATS JetStream also needs backup, run it separately per your Broker backup policy (`pg_dump` does not include Broker data).

---

## 1. Create a Custom-Format Backup and Verify Its Hash

After setting `SOURCE_DSN` in the same terminal session, run (output files are written to the current working directory):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Validate that SOURCE_DSN is a valid PostgreSQL URI
if ([string]::IsNullOrWhiteSpace($env:SOURCE_DSN)) { throw 'SOURCE_DSN is required' }
$sourceUri = $null
if (-not [System.Uri]::TryCreate($env:SOURCE_DSN, [System.UriKind]::Absolute, [ref]$sourceUri) -or
    $sourceUri.Scheme -notin @('postgres', 'postgresql')) {
    throw 'SOURCE_DSN must be an absolute postgres:// or postgresql:// URI'
}

# 1. Create a custom-format backup archive
$backupFile = Join-Path $PWD ("pangolin-" + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.dump')
pg_dump --format=custom "--file=$backupFile" "--dbname=$env:SOURCE_DSN"
if ($LASTEXITCODE -ne 0) { throw 'pg_dump failed' }

# 2. Verify the archive TOC listing is readable (confirms the file is not corrupted)
pg_restore --list "$backupFile" > "$backupFile.list"
if ($LASTEXITCODE -ne 0) { throw 'pg_restore could not read the archive' }

# 3. Generate SHA-256 for off-host storage verification
Get-FileHash -Algorithm SHA256 -LiteralPath $backupFile
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail

# Validate that SOURCE_DSN is a valid PostgreSQL URI
: "${SOURCE_DSN:?SOURCE_DSN is required}"
case "$SOURCE_DSN" in
  postgres://* | postgresql://*) ;;
  *) echo "SOURCE_DSN must be an absolute postgres:// or postgresql:// URI" >&2; exit 1 ;;
esac

# 1. Create a custom-format backup archive
BACKUP_FILE="$PWD/pangolin-$(date +%Y%m%d-%H%M%S).dump"
pg_dump --format=custom --file="$BACKUP_FILE" --dbname="$SOURCE_DSN"

# 2. Verify the archive TOC listing is readable (confirms the file is not corrupted)
pg_restore --list "$BACKUP_FILE" > "$BACKUP_FILE.list"

# 3. Generate SHA-256 for off-host storage verification
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$BACKUP_FILE"
else
  shasum -a 256 "$BACKUP_FILE"
fi
```

</TabItem>
</Tabs>

> **Note**: `pg_restore --list` only proves the archive format is readable; true restorability must be verified by actually restoring into an empty database in Step 2 below. Before restoring, prepare the original owner, app, worker, and migrator roles and grants according to your role management process.

---

## 2. Restore Into a Fresh Isolated Empty Database (Without Overwriting Existing DBs)

The scripts below automatically generate a fresh restore database name (`pangolin_restore_<32hex>`) and never overwrite or drop an existing database:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Verify ADMIN_DSN and that the backup file from the previous step exists
if ([string]::IsNullOrWhiteSpace($env:ADMIN_DSN)) { throw 'ADMIN_DSN is required' }
$adminUri = $null
if (-not [System.Uri]::TryCreate($env:ADMIN_DSN, [System.UriKind]::Absolute, [ref]$adminUri) -or
    $adminUri.Scheme -notin @('postgres', 'postgresql')) {
    throw 'ADMIN_DSN must be an absolute postgres:// or postgresql:// URI'
}
if (-not (Test-Path -LiteralPath $backupFile -PathType Leaf)) { throw 'Backup file was not found in this PowerShell session' }

# Automatically build a unique safe target database name and URI
$restoreDb = "pangolin_restore_$([System.Guid]::NewGuid().ToString('N'))"
if ($restoreDb -notmatch '^pangolin_restore_[0-9a-f]{32}$') { throw 'Generated restore database name is invalid' }
$restoreUriBuilder = [System.UriBuilder]::new($adminUri)
$restoreUriBuilder.Path = "/$restoreDb"
$restoreDsn = $restoreUriBuilder.Uri.AbsoluteUri

# Create a fresh empty DB and restore strictly with --exit-on-error (abort on any error)
createdb "--maintenance-db=$env:ADMIN_DSN" "$restoreDb"
if ($LASTEXITCODE -ne 0) { throw 'Could not create the new restore database' }

pg_restore --exit-on-error "--dbname=$restoreDsn" "$backupFile"
if ($LASTEXITCODE -ne 0) { throw 'pg_restore failed; keep the target isolated for investigation' }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail

# Verify ADMIN_DSN and that the backup file from the previous step exists
: "${ADMIN_DSN:?ADMIN_DSN is required}"
case "$ADMIN_DSN" in
  postgres://* | postgresql://*) ;;
  *) echo "ADMIN_DSN must be an absolute postgres:// or postgresql:// URI" >&2; exit 1 ;;
esac
test -f "${BACKUP_FILE:?BACKUP_FILE was not found in this shell session}"

# Automatically generate a unique safe target database name and replace the ADMIN_DSN path (preserving query parameters)
RESTORE_HEX=$( (uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid) | tr -d '-' | tr '[:upper:]' '[:lower:]')
RESTORE_DB="pangolin_restore_${RESTORE_HEX}"
case "$RESTORE_DB" in
  pangolin_restore_[0-9a-f]*) test "${#RESTORE_DB}" -eq 49 ;;
  *) echo "Generated restore database name is invalid" >&2; exit 1 ;;
esac
ADMIN_NO_QUERY="${ADMIN_DSN%%\?*}"
ADMIN_QUERY=""
if [ "$ADMIN_NO_QUERY" != "$ADMIN_DSN" ]; then
  ADMIN_QUERY="?${ADMIN_DSN#*\?}"
fi
RESTORE_DSN="${ADMIN_NO_QUERY%/*}/${RESTORE_DB}${ADMIN_QUERY}"

# Create a fresh empty DB and restore strictly with --exit-on-error (abort on any error)
createdb --maintenance-db="$ADMIN_DSN" "$RESTORE_DB"
pg_restore --exit-on-error --dbname="$RESTORE_DSN" "$BACKUP_FILE"
```

</TabItem>
</Tabs>

If `pg_restore` fails, keep the isolated database and command logs for investigation, and create a new database name on the next attempt rather than overwriting the same target repeatedly.

---

## 3. Independently Verify 4 Critical Dimensions (Before Opening Traffic)

Do **not point the API or Worker at the restored database** until all 4 checks pass:

1. **Data and Owner integrity**: Compare row counts and stable checksums table by table; confirm every business row's `tenant_id`, `owner_scope_kind`, `owner_scope_id`, the neutral `resource_scopes` catalog, Organization memberships, and pending Outbox/Inbox/Job records are preserved intact (never rewrite unknown or revoked owners to tenant).
2. **RLS and least-privilege roles**: Confirm tenant business tables still have `RLS` and `FORCE ROW LEVEL SECURITY` enabled, policies allow only exact owners, and the `app`/`worker` accounts are not `superuser`/`table owner`/`BYPASSRLS`. Test directly with the `app` account: its own owner rows are visible, while cross-Tenant/Scope queries return zero rows or are rejected.
3. **Schema and Profile consistency**: Verify Goose Migration versions are complete, and run the target Runtime compatibility check to confirm the Profile matches (never attach a schema containing organization data to a `tenant-only` process).
4. **Pending work and Broker reconciliation**: Verify Outbox, Inbox, and Jobs counts by status, oldest timestamp, and leases, and confirm Broker backups and deduplication windows are intact before resuming Workers.

> **RPO / RTO measurement rule**: Record verification logs, backup hashes, source commits, and migration versions in your operations log. **Write-stopped drills cannot be claimed as production RPO**; true RPO must be measured against production backup intervals under continuous writes, and RTO runs from incident start until service restoration and reconciliation are complete.

---

## 4. Co-Versioned Upgrade Verification Flow

Before upgrading, ensure the application Runtime, `pangolin` CLI, and target release version align (see [Choosing a Version and Upgrading](../reference/upgrading.md) and [Spec and Upgrade CLI Reference](../reference/cli-openapi-upgrade.md) for detailed steps). Run the following in sequence at the CLI-generated project root:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
go test ./...
if ($LASTEXITCODE -ne 0) { throw 'go test failed' }
pangolin doctor
if ($LASTEXITCODE -ne 0) { throw 'pangolin doctor failed' }
go run ./cmd/migrate
if ($LASTEXITCODE -ne 0) { throw 'migration command failed' }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail
go test ./...
pangolin doctor
go run ./cmd/migrate
```

</TabItem>
</Tabs>

- `go run ./cmd/migrate` applies to generated projects that include that entrypoint (requiring `PANGOLIN_MIGRATION_DSN`); custom projects should invoke their own deployment migration entrypoint (API startup never executes DDL automatically).
- Switching between `tenant-only` and `organization-enabled` requires planning and running a [forward migration](../data/migrations.md)—never just flip a config flag. Event `SchemaVersion` is also independent of the Framework version; upgrading the framework does not rewrite published event formats.

---

## 5. Resuming Service and Rollback Principles

Once all checks pass, point the API and Worker to the restored target, start a Runtime matching the Profile, and wait until `/readyz` returns `204` and observability dashboards confirm healthy queues before re-enabling external writes.

If an upgrade migration is incompatible or verification fails, keep the restored target isolated, preserve the original database for comparison, and apply a **reviewed forward fix** or rebuild a fresh target from a verified backup—**never treat Down Migrations or overwriting the production database as routine recovery**.

## Next Steps

- [Deploying Database Migrations](../data/migrations.md)
- [Choosing a Version and Upgrading](../reference/upgrading.md)
- [Capacity, Shutdown, and Recovery](operations.md)
