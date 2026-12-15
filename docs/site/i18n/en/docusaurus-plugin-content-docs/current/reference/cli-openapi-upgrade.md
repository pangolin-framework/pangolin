---
title: "Specs & Upgrades: pangolin generate openapi and pangolin upgrade"
description: Export OpenAPI 3.1 specifications with pangolin generate openapi and safely upgrade the bundled framework/ runtime using upgrade plan, --dry-run, runtime, and verify.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

This page covers two project maintenance commands:
1. **`pangolin generate openapi`**: Exports the OpenAPI 3.1 JSON specification for the active profile while protecting manual edits.
2. **`pangolin upgrade`**: Safely upgrades the generated project's bundled `framework/` runtime via a four-step three-way diff workflow.

> **Scope Split**: This page focuses on CLI flags, command output, backups, and rollback steps. For version governance policy, dependency pinning strategies, and definitions of all seven three-way diff classifications, see the **[Version Selection & Safe Upgrade Guide](upgrading.md)**.

---

## 1. Export OpenAPI 3.1 Specification: `pangolin generate openapi`

```text
pangolin generate openapi
```

### Behavior and Re-entrancy Protection

- Reads `profile` (`tenant-only` or `organization-enabled`) from `pangolin.json` in the generated project root and writes the matching OpenAPI 3.1 JSON spec to **`openapi.json`** at the project root.
  - `tenant-only` includes the core Bookstore API (`POST /books`, `GET /books/{id}`, health checks).
  - `organization-enabled` additionally includes full Enterprise/Organization governance endpoints and scope header definitions.
- **Idempotent re-entry**: If `openapi.json` already exists and matches the template exactly, the command succeeds cleanly (exit code 0) without modifying the file.
- **Protects manual edits**: If `openapi.json` exists and has been manually modified, the CLI preserves the existing file and fails with:
  ```text
  openapi.json differs; existing file preserved
  ```

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Generate openapi.json in the generated project root
pangolin generate openapi
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Generate openapi.json in the generated project root
pangolin generate openapi
```

</TabItem>
</Tabs>

---

## 2. Safely Upgrade the Bundled Runtime: `pangolin upgrade`

Projects created by `pangolin new` include a bundled `framework/` directory and `runtime-manifest.json`. After installing a newer `pangolin` CLI, always run these four subcommands in order from the **generated project root**:

| Step | Command | Writes to Disk? | Purpose & Blocking Conditions |
|---|---|---|---|
| **1. Preview Diff** | `pangolin upgrade plan` | No (read-only) | Prints current version, target version, build revision, per-file three-way classification, and change counts for `api inventory`, `migrations`, and `settings/config`. Exits non-zero if any `conflict` or `missing` entry exists. |
| **2. Dry Run** | `pangolin upgrade --dry-run` | No (read-only) | Runs the same full three-way diff and baseline capability checks as `plan` without touching files; ideal for CI or pre-deployment gates. |
| **3. Apply Upgrade** | `pangolin upgrade runtime` | Yes (backup first, then atomic swap) | Acquires the project lock, re-verifies zero conflicts, backs up to `.pangolin-backup/<UTC>/`, stages and verifies all SHA-256 checksums, and atomically swaps `framework/`, `runtime-manifest.json`, and `pangolin.json`. |
| **4. Verify Integrity** | `pangolin upgrade verify` | No (read-only) | Verifies `pangolin.json` version, `runtime-manifest.json`, and every local `framework/` SHA-256 checksum, then runs `go build ./...`, `go test ./...`, and `go vet ./...` with `-mod=readonly`. |

### Dual-Environment Four-Step Upgrade Example

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Step 1: Read-only preview of versions and file diffs
pangolin upgrade plan

# Step 2: Read-only dry run to confirm zero conflicts or missing files
pangolin upgrade --dry-run

# Step 3: Back up and apply the new framework/ runtime
pangolin upgrade runtime

# Step 4: Verify all checksums and run build / test / vet with -mod=readonly
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Step 1: Read-only preview of versions and file diffs
pangolin upgrade plan

# Step 2: Read-only dry run to confirm zero conflicts or missing files
pangolin upgrade --dry-run

# Step 3: Back up and apply the new framework/ runtime
pangolin upgrade runtime

# Step 4: Verify all checksums and run build / test / vet with -mod=readonly
pangolin upgrade verify
```

</TabItem>
</Tabs>

### Expected Output Summary

This example upgrades an unmodified Organization project from v0.8.2. The `migrations` count includes Go code and documentation under the migration package. Three new files are SQL migrations.

- **`upgrade plan` / `--dry-run`**:
  ```text
  current version: 0.8.2
  target version: 0.8.3
  framework/modules/organization/migrations/3100005_authority_reads.sql add
  ...
  api inventory: 2 public Go file(s) changed
  migrations: 5 file(s) changed
  settings/config: 0 file(s) changed
  ```
- **`upgrade runtime`** (prints the created backup path and rollback instructions at the end):
  ```text
  upgraded runtime to 0.8.3
  backup: .pangolin-backup/20261215T075601Z
  rollback: ...
  ```
- **`upgrade verify`**:
  ```text
  [PASS] project files
  [PASS] runtime manifest
  [PASS] go build ./...
  [PASS] go test ./...
  [PASS] go vet ./...
  [PASS] upgrade verify
  ```

---

## 3. Automatic Recovery and Manual Rollback

- **Automatic recovery on failure**: If checksum verification fails during or immediately after `upgrade runtime` (or if `Ctrl+C` interrupts the swap), the CLI automatically attempts to restore `framework/`, `runtime-manifest.json`, and `pangolin.json` from `.pangolin-backup/<UTC>/` and the staging area.
- **Manual rollback after upgrade**: If application behavior regresses after an upgrade, replace `<UTC>` below with the backup directory printed by `upgrade runtime` to restore completely:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$backup = '.pangolin-backup/<UTC>'
Remove-Item -Recurse -Force .\framework
Copy-Item -Recurse "$backup\framework" .\framework
Copy-Item "$backup\runtime-manifest.json" .\runtime-manifest.json
Copy-Item "$backup\pangolin.json" .\pangolin.json
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
BACKUP='.pangolin-backup/<UTC>'
rm -rf ./framework
cp -R "$BACKUP/framework" ./framework
cp "$BACKUP/runtime-manifest.json" ./runtime-manifest.json
cp "$BACKUP/pangolin.json" ./pangolin.json
```

</TabItem>
</Tabs>

If the upgrade introduces new SQL migrations, run `go run ./cmd/migrate` after verification passes and before restarting the API (if you ever need to restore the database, follow [Backup, Restore, and Upgrade Checks](../platform/backup-restore.md) instead of down migrations).

---

## 4. Common Blocks and Error Messages

| Error Message | Cause | Remediation |
|---|---|---|
| `upgrade plan blocked: conflict or missing files` / `upgrade runtime refused: conflict or missing files` | Managed files inside `framework/` were edited or deleted locally | Inspect the printed `conflict` (`base`/`local`/`target` SHA-256) or `missing` paths, restore or resolve differences, then re-run `upgrade plan` |
| `upgrade refused: profile switch is not an in-place upgrade` | `profile` in `pangolin.json` was changed and differs from the `runtime-manifest.json` baseline | Switching between `tenant-only` and `organization-enabled` is not an in-place upgrade; follow [Deployment Database Migrations](../data/migrations.md) for forward migration |
| `upgrade refused: realtime capability switch is not an in-place upgrade` | The `realtime` flag in `pangolin.json` was changed and differs from baseline | Cannot toggle realtime capability by editing config alone; plan migration per the [Version Selection & Safe Upgrade Guide](upgrading.md) |
| `upgrade runtime refused: project changed while planning; rerun upgrade plan` | Project files changed between planning and applying | Ensure no other editor or script is modifying files, then re-run `upgrade plan` |
| `upgrade verify: stale pangolin.json version ...` | `upgrade runtime` has not run yet or versions mismatch | Confirm `upgrade runtime` completed and run `verify` with the matching CLI version |
