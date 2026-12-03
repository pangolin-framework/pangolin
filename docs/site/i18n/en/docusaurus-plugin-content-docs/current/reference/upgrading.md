---
title: Version Selection & Safe Upgrade Guide
description: How to pin panGOlin dependency versions, standard pre-upgrade checks, and safely upgrading generated projects with pangolin upgrade.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Where You Are in the Architecture**: `Version Governance & Maintenance` **`[ Pin Release Tag -> Preview Upgrade Impact (upgrade plan) -> Backup & Migrate -> Verify & Rollback Plan ]`**

This guide corresponds to **panGOlin v0.3.0-dev** (released `v0.2.0` and `v0.1.0` snapshots remain frozen in the version dropdown). When future versions are released, historical docs and code samples are frozen and preserved.

---

## Upgrading from `v0.2.0` to `v0.3.0`: Defect Fixes & New Migrations

:::tip[New in v0.3.0]
Alongside the new authentication and API governance modules, `v0.3.0` remediates **18 core audit defects (`PGL-001`–`PGL-018`)** found in `v0.2.0`, covering concurrent queue backpressure, UOW resource cleanup, version overflow, DataFilter type safety, SQLite concurrency, and `archguard` bypass hardening.
:::

| Area | `v0.2.0` Defect Fixed / Hardened Behavior | Upgrade Notes |
|---|---|---|
| **Outbox / Inbox / Jobs Concurrent Capacity** (`events/database`, `platform/jobs/database`) | Fixed a race where concurrent writes checking capacity via `COUNT(*)` could overshoot limits; replaced with atomic $O(1)$ `queue_counters` row locking with synchronized reclamation on `Purge`/completion across PostgreSQL, MySQL, and SQLite | Apply **`3200003_events_capacity.sql`** and **`4000002_jobs_capacity.sql`** |
| **UOW `Begin` Cleanup & Typed-Nil Guard** (`persistence/uow`) | Fixed potential connection leaks and panics when a custom `Resource.Begin` returns an error alongside an opened `Transaction` or a Go typed-nil interface; abandoned transactions now automatically `Rollback`/`Release` within `CleanupTimeout` | Non-breaking, active automatically |
| **Optimistic Lock Overflow Guard** (`domain`, `persistence/database`) | Added `domain.ErrVersionOverflow` and `domain.ValidateNextVersion` to prevent silent `int64` wraparound when incrementing `math.MaxInt64` | `NextVersion` returns `ErrVersionOverflow` at `MaxInt64` |
| **DataFilter Strict Typing & Explicit Protection** (`persistence/datafilter`) | Replaced fragile type-name heuristics with explicit `datafilter.RegisterProtected[F]()`, recursive embedded-type inspection, and security capability contracts protecting `scope`/`tenancy`/`database.Owner`; rejects multi-level pointers (`**T`) and unnamed types without false-positively blocking business types containing `tenant` | Register custom security boundary types via `datafilter.RegisterProtected[T]()` |
| **SQLite Default Pool Pragmas** (`persistence/sqlite`) | File-backed SQLite now appends `_pragma=busy_timeout(5000)` and `_pragma=journal_mode(WAL)` by default (while still enforcing `foreign_keys(1)`), eliminating immediate `SQLITE_BUSY` failures under concurrent readers/writers | Callers may override `busy_timeout`/`journal_mode` in DSN; `foreign_keys(1)` stays enforced |
| **`tools/archguard` Semantic Hardening & Permission Check** | Added aliased-import & function-value tracking, SQL comment stripping, strict `WHERE`/`ON` soft-delete predicate verification (closing `SELECT deleted_at` / comment bypasses), mandatory non-empty `reason=...` on escape directives, and `DefinedPermissions` (`PERMISSION_UNDEFINED`) | Ensure existing escape comments include a non-empty `reason=...` |
| **`kernel/vfs` Typed-Nil Guard & Race Fixes** | `MountLayer` rejects typed-nil `fs.FS` values before runtime panic; fixed concurrent test races in `kernel/module` and `security/keyring`, and added 8 core benchmarks | Non-breaking |

### New Framework Migration Versions in `v0.3.0`

- **Core capacity fixes (required when upgrading existing deployments)**: `3200003_events_capacity.sql` (`events/database`), `4000002_jobs_capacity.sql` (`platform/jobs/database`)
- **Optional `v0.3.0` modules**: `4200001_keyring.sql`, `4300001_permissions.sql`, `4300002_settings.sql`, `4400001_identity.sql`, `4400002_identity_oidc.sql`, `4500001_apikey.sql`, `4600001_deviceauth.sql` (application migrations remain at `5000000+`)

---

## 1. How to Pin Dependencies Deterministically

- **Standard Go projects**: Pin an exact release tag in `go.mod` via `go get github.com/pangolin-framework/pangolin@v0.3.0` (or `@v0.2.0`), and commit both `go.mod` and `go.sum` to version control so local builds and CI resolve identical dependency versions.
- **CLI-generated projects**: Keep your installed `pangolin` CLI (`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.3.0`), bundled `framework/`, and `runtime-manifest.json` aligned on the same version; always perform upgrades using the target version's `pangolin upgrade` with three-way diffing and checksum verification.

---

## 2. Four Standard Checks Before Upgrading Any App

1. Review target version documentation and API/required-config changes (remember that **event `SchemaVersion` is independent of the framework version**—never mutate existing published event formats in place during a framework upgrade).
2. Update dependencies in an isolated test environment first and run the full test suite.
3. Verify database schema compatibility; if schema changes are included, always take and verify a backup per [Backup, Restore, and Upgrade Checks](../platform/backup-restore.md).
4. Confirm your rollback plan, run deployment migrations first, and then roll out API and Worker binaries.

---

## 3. Safe Upgrade Workflow for CLI-Generated Projects (`pangolin upgrade`)

For projects created with `pangolin new`, the framework provides a four-step workflow designed around **preview first, zero silent overwrites, automatic backups, and verifiable rollback** (run with the target version's matching CLI from the generated project root; for complete flags, expected output, and rollback commands, see [Specs & Upgrades CLI Reference](cli-openapi-upgrade.md)):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Step 1: Read-only preview of version differences and per-file classifications (zero writes)
pangolin upgrade plan

# Step 2: Read-only dry run for conflicts or missing files; exits non-zero on conflict (zero writes)
pangolin upgrade --dry-run

# Step 3: Safely apply new framework/ and manifest when conflict-free (auto-backups to .pangolin-backup/<UTC>/)
pangolin upgrade runtime

# Step 4: Read-only check of version, all checksums, and build / test / vet with -mod=readonly
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Step 1: Read-only preview of version differences and per-file classifications (zero writes)
pangolin upgrade plan

# Step 2: Read-only dry run for conflicts or missing files; exits non-zero on conflict (zero writes)
pangolin upgrade --dry-run

# Step 3: Safely apply new framework/ and manifest when conflict-free (auto-backups to .pangolin-backup/<UTC>/)
pangolin upgrade runtime

# Step 4: Read-only check of version, all checksums, and build / test / vet with -mod=readonly
pangolin upgrade verify
```

</TabItem>
</Tabs>

### Understanding the 7 Three-Way Diff Classifications in `plan`

| Classification | State (Base / Local / Target) | `upgrade runtime` Behavior |
|---|---|---|
| `unchanged` | All three match identically | Untouched |
| `update` | Unmodified locally; updated in target release | Safely updated to target version |
| `keep` | Local file already matches target version | Local file preserved |
| `add` | New managed file added in target release | Added automatically |
| `remove` | Existed in base, unmodified locally, removed in target | Safely removed |
| `conflict` | Both local and target changed the file, or a changed managed file was deleted locally | **Refuses to apply**; prints only path and SHA-256 (never leaks file contents), never silently overwrites |
| `missing` | Unchanged between base and target, but deleted locally | **Refuses to apply**; prompts to restore or resolve |

- If `runtime` introduces new SQL migrations, run `go run ./cmd/migrate` after verification passes and before starting the API.
- If a failure occurs mid-apply, the CLI automatically attempts to restore from `.pangolin-backup/<UTC>/` and prints explicit rollback instructions (see [Specs & Upgrades CLI Reference](cli-openapi-upgrade.md#3-automatic-recovery-and-manual-rollback) for Windows PowerShell and Bash manual restore steps).
- **Items still requiring human review**: The API/migration/settings change counts in `plan` are classification summaries only—DB migrations, event schema compatibility, profile switches, and third-party compatibility still require engineer review.

### Do Not Switch Organization Profile via Config Edits
`tenant-only` and `organization` have distinct dependency graphs and database schemas and cannot be switched by editing `pangolin.json`. Enabling organizations on an existing project requires [forward migration and inventory checks](../data/migrations.md); API startup refuses to become ready if the database profile does not match.
