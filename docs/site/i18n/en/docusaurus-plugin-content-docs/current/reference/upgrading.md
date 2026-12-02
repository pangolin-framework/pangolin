---
title: Version Selection & Safe Upgrade Guide
description: How to pin panGOlin dependency versions, standard pre-upgrade checks, and safely upgrading generated projects with pangolin upgrade.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Where You Are in the Architecture**: `Version Governance & Maintenance` **`[ Pin Release Tag -> Preview Upgrade Impact (upgrade plan) -> Backup & Migrate -> Verify & Rollback Plan ]`**

This guide corresponds to **panGOlin v0.2.0**. Use the version dropdown in the navbar to switch documentation versions; when future versions are released, historical docs and code samples are frozen and preserved.

---

## 1. How to Pin Dependencies Deterministically

- **Standard Go projects**: Pin an exact release tag in `go.mod` via `go get github.com/pangolin-framework/pangolin@v0.2.0`, and commit both `go.mod` and `go.sum` to version control so local builds and CI resolve identical dependency versions.
- **CLI-generated projects**: Keep your installed `pangolin` CLI (`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.2.0`), bundled `framework/`, and `runtime-manifest.json` aligned on the same version; always perform upgrades using the target version's `pangolin upgrade` with three-way diffing and checksum verification.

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
