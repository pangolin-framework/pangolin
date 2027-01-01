---
title: pangolin CLI Reference
description: How to install the pangolin CLI, working directory rules, subcommand navigation, global naming and safety guards, full environment variable reference, and differences from examples/bookstore.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Prerequisite**: If this is your first time using the CLI, we recommend following [Build Your Own Bookstore with the CLI](../tutorials/generated-bookstore.md) first. The development branch CLI and generated runtime track **`0.12.0-dev`** (latest released stable version: **`v0.11.1`**).

---

## 1. Install and Verify the `pangolin` CLI

Install the latest released stable version **`v0.11.1`** of the `pangolin` CLI using standard `go install` (no `v0.12.0` tag has been published yet), and verify its version output:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Install the v0.11.1 CLI (ensure "$(go env GOPATH)\bin" is in your PATH)
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# Verify version and help output
pangolin --version
pangolin --help
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Install the v0.11.1 CLI (ensure "$(go env GOPATH)/bin" is in your PATH)
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# Verify version and help output
pangolin --version
pangolin --help
```

</TabItem>
</Tabs>

You can also download the prebuilt binary for your OS from [GitHub Releases](https://github.com/pangolin-framework/pangolin/releases/tag/v0.11.1) and place it on your `PATH`. To build from source instead, run `go install ./cmd/pangolin` from the `pangolin` repository root. All subpages below invoke `pangolin` directly.

---

## 2. Working Directory Rules

There is one core rule governing where commands must be executed:

- **`pangolin new`**: Must be run from the **parent directory** of your target project directory (it creates `<name>/` under the current directory).
- **`pangolin secrets`**: Walks upward for `pangolin.json` or `go.mod` to resolve `--service`; with explicit `--service NAME`, it can run from any directory.
- **All other project-scoped subcommands** (`module add`, `migrate`, `doctor`, `seed`, `generate openapi`, `upgrade`): Must always be run from the **root directory of the generated project** (the directory containing the regular file `pangolin.json`).

If you run a project-scoped subcommand outside a project root (or if `pangolin.json` is not a regular file, or its version does not match the CLI), the CLI aborts immediately with a non-zero exit code.

---

## 3. Subcommand Quick Navigation

Every command supports `--help` (for example, `pangolin new --help`, `pangolin module add --help`, `pangolin upgrade --help`) and always exits with a non-zero status on failure.

| Category | Core Commands | Detailed Guide |
|---|---|---|
| **Create Project** | `pangolin new NAME --template modular-monolith [--with organization] [--realtime] [--postgres-rls=enforced\|app_only]` | [Creating a Project: `pangolin new`](cli-new.md) |
| **Add Business Module** | `pangolin module add NAME [--depends ...] [--preset service\|crud\|scope] [--kind SCOPE_KIND] [--parent PARENT_KIND] [--authority local\|external]` | [Adding Modules: `pangolin module add`](cli-module.md) |
| **Database Migrations** | `pangolin migrate create`, `pangolin migrate status`, `pangolin migrate reconcile-rls --mode=enforced\|app_only`, `go run ./cmd/migrate` | [Database Migrations: `pangolin migrate`](cli-migrate-doctor.md) |
| **Architecture Iron Cage Check** | `pangolin check [--json]` | [Architecture Guardrails & AI Anti-Patterns](archguard-and-anti-patterns.md) |
| **Environment Diagnostics** | `pangolin doctor [--live]` | [Environment Diagnostics: `pangolin doctor`](cli-doctor.md) |
| **Data Seeding** | `pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]` | [Data Seeding: `pangolin seed`](cli-seed.md) |
| **Spec Export** | `pangolin generate openapi` | [Spec Export: `pangolin generate openapi`](cli-openapi-upgrade.md) |
| **Safe Runtime Upgrade** | `pangolin upgrade plan \| --dry-run \| runtime \| verify` | [Safe Upgrade: `pangolin upgrade`](cli-upgrade.md) |
| **Middleware Order Check** | `pangolin middleware-check -dir .` | [HTTP Middleware & DI Binding](../security/http-middleware.md) |
| **Value Object Codec Generation** | `pangolin vo -dir <pkg> -versions <N> [-check]` | [Value Objects (`tools/vogen`)](../data/value-objects.md) |
| **Local Dev Secrets** | `pangolin secrets set\|get\|remove\|list\|clear [--store user-secrets\|oskeyring] [--service NAME]` | [Local Dev Secrets: `pangolin secrets`](cli-secrets.md) |
| **Version & Help** | `pangolin --version`, `pangolin --help` | This page |

---

## 4. Global Naming, Flag, and Safety Guard Rules

### Naming and Argument Order Rules

- **Argument position**: The positional `NAME` argument must appear **before** any flags; subsequent flags may be provided in any order.
- **Project name** (`new NAME`): Must match `^[a-z][a-z0-9_-]{0,47}$` (starts with a lowercase letter, max 48 characters, only lowercase letters, digits, `_`, and `-`).
- **Module and migration names** (`module add NAME`, `migrate create NAME`): Must match `^[a-z][a-z0-9_]{0,47}$` (starts with a lowercase letter, max 48 characters, only lowercase letters, digits, and `_`; all Go keywords and `main` are rejected).
- **Strict argument validation**: Any unknown flag, extra positional argument, or unknown preset is rejected immediately without producing partial files (`--preset` supports `service`, `crud`, and `scope`).

### Atomic Writes and File Protection

- **Atomic staging**: Both `new` and `module add` generate all files in a staging directory first and commit them with a single rename only after validation succeeds; any mid-flight failure cleans up the staging directory and rolls back, never leaving a half-created directory.
- **Concurrency lock**: `module add` and `upgrade runtime` acquire `.pangolin-module.lock` to prevent concurrent modifications in the same project directory.
- **Never overwrite user edits**:
  - `new` rejects an already existing target path (`target already exists; no files changed`).
  - `module add` rejects duplicate module names, existing directories, and a manually edited `modules/registry.go` (`module registry was edited; existing files preserved`).
  - `migrate create` rejects duplicate migration suffixes within the same module.
  - `generate openapi` is safely re-entrant when the file matches the template; if differences exist, it preserves the existing file and returns an error.
- **Path and symlink protection**: Rejects path traversal escaping the project root (`..`) and refuses to write managed files through symbolic links.

---

## 5. Complete Environment Variable Reference

The environment variables used by CLI-generated projects and development commands are listed below. **Always inject sensitive connection strings (DSNs) and credential secrets via environment variables—never pass them as CLI flags or log them.**

| Environment Variable | Applies To | Default / Format | Description |
|---|---|---|---|
| `PANGOLIN_MIGRATION_DSN` | `cmd/migrate`, `migrate status`, `doctor --live` | None (required) | Deployment database DSN with DDL and Goose version-table privileges |
| `PANGOLIN_DSN` | Generated API, `doctor --live` | None (required) | Least-privilege RLS-enforced application role (`pangolin_app`) DSN |
| `PANGOLIN_AUTHORITY_DSN` | Generated API | None (required) | Worker connection for Tenant eligibility, events and inventory checks. |
| `PANGOLIN_SCOPE_AUTHORITY_DSN` | Generated API | Optional | Organization metadata reader with `pangolin_scope_authority`. Defaults to `PANGOLIN_AUTHORITY_DSN` when unset. |
| `PANGOLIN_POSTGRES_RLS_MODE` | Generated API, `cmd/migrate` | Optional (default `enforced`) | Overrides PostgreSQL RLS posture: `enforced` (`FORCE RLS` + three-role separation) or `app_only` (app-layer enforcement only, no `CREATEROLE`). |
| `PANGOLIN_ISSUER` | Generated API, `devidp` | Compose default `http://localhost:${PANGOLIN_IDP_PORT:-18280}` | Trusted JWT issuer |
| `PANGOLIN_JWKS_URL` | Generated API | Compose default `http://idp:8080/jwks.json` | Public JWKS endpoint URL used to verify RS256 JWT signatures |
| `PANGOLIN_LISTEN` | Generated API (native run) | `127.0.0.1:18081` (`0.0.0.0:8080` inside Compose) | HTTP server listen address |
| `PANGOLIN_API_URL` | `doctor --live` | Defaults to `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}` | Target base URL for `/livez` and `/readyz` health checks |
| `PANGOLIN_PG_PORT` | Generated `compose.yaml` | `15642` | Local loopback port for PostgreSQL |
| `PANGOLIN_IDP_PORT` | Generated `compose.yaml` | `18280` | Local loopback port for the development IdP |
| `PANGOLIN_API_PORT` | Generated `compose.yaml`, `doctor --live` | `18281` | Local loopback port for the generated API |
| `PANGOLIN_REALTIME_NATS_URL` | `--realtime` API | None (required when realtime is enabled) | NATS JetStream connection URL |
| `PANGOLIN_REALTIME_STREAM` | `--realtime` API | None (required when realtime is enabled) | JetStream limits-retention file stream name |
| `PANGOLIN_REALTIME_SUBJECT` | `--realtime` API | None (required when realtime is enabled) | Dedicated literal subject |
| `PANGOLIN_REALTIME_INTROSPECTION_URL` | `--realtime` API | None (required when realtime is enabled) | HTTPS token introspection endpoint |
| `PANGOLIN_REALTIME_INTROSPECTION_ID` / `PANGOLIN_REALTIME_INTROSPECTION_SECRET` | `--realtime` API | None (required when realtime is enabled) | Introspection client credentials |
| `PANGOLIN_REALTIME_ORIGINS` | `--realtime` API | Empty (same-origin) | Comma-separated allowlist for cross-origin browser deployments |

---

## 6. Differences from Built-in `examples/bookstore`

Do not confuse a standalone CLI-generated project with the `examples/bookstore` sample inside the framework repository:

| Comparison | CLI-Generated Project (`pangolin new`) | Built-in Framework Example ([Bookstore API Reference](bookstore-api.md)) |
|---|---|---|
| `POST /books` success status | **HTTP 200** (requires `Idempotency-Key` header) | **HTTP 201** |
| Book response fields | `id`, `title` | `id`, `title`, `version` |
| Built-in service topology | Single Compose stack with `postgres`, `idp`, `migrate`, `api` (attach an Outbox Worker separately as needed) | Separate `examples/bookstore/cmd/api` and `cmd/worker` processes + NATS |
| Organization governance support | `--with organization` includes full governance control plane and OpenAPI | Defaults to `tenant-only` demo |
| Realtime communication support | `--realtime` includes `/hub` and `/hub/negotiate` SignalR endpoints | Demonstrated separately in `examples/realtime` |
