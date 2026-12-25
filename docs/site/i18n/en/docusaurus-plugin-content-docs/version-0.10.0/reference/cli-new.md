---
title: "Creating a Project: pangolin new"
sidebar_label: new
description: Create a standalone tenant-only, organization-enabled, or SignalR realtime Go project with pangolin new, inspect the directory layout, and run the startup verification flow.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

`pangolin new` creates a brand-new, independently buildable and testable Go modular monolith project in the **current working directory**, bundled with the matching `0.10.0` `framework/` runtime and `runtime-manifest.json` checksum manifest.

> **Working Directory Reminder**: Switch to the **parent directory** of your target project before running `pangolin new`.

---

## 1. Syntax and Flags

```text
pangolin new NAME --template modular-monolith [--with organization] [--realtime]
```

| Argument / Flag | Required | Default | Valid Values & Description |
|---|---|---|---|
| `NAME` | Yes (positional, must precede flags) | None | Project directory name and Go module suffix (`example.com/<NAME>`). Must match `^[a-z][a-z0-9_-]{0,47}$` |
| `--template` | No | `modular-monolith` | Project template; currently only `modular-monolith` is supported |
| `--with` | No | Empty (`tenant-only`) | Pass `organization` to switch to the `organization-enabled` profile |
| `--realtime` | No | `false` | Adds the optional SignalR realtime module (`/hub`, `/hub/negotiate`, and `REALTIME.md`); combinable with default or `--with organization` |

---

## 2. Profile and Capability Combinations

| Combination | Command | `pangolin.json` Fields | Included Capabilities & Differences |
|---|---|---|---|
| **Tenant-only (default)** | `pangolin new bookstore --template modular-monolith` | `"profile": "tenant-only"` | Includes only `persistence`, `authorization`, and `bookstore`. **Does not include any organization packages, schemas, or governance routes**; data belongs strictly to `tenant/<TenantID>`. |
| **Organization-enabled** | `pangolin new bookstore-org --template modular-monolith --with organization` | `"profile": "organization-enabled"` | Adds the full `modules/organization` module, Enterprise/Organization governance HTTP routes, ScopeAware schema migrations, and matching OpenAPI spec. |
| **SignalR Realtime enabled** | Either command above with `--realtime` | `"realtime": true`, `realtime` added to module list | Mounts `modules/realtime` (`/hub`, `/hub/negotiate`), JetStream receiver wiring, and `REALTIME.md` setup instructions (note: the API binary does not include an Outbox Worker; run a separate dispatcher per `REALTIME.md`). |

> **Never switch profiles by editing `pangolin.json` alone**: `tenant-only` and `organization-enabled` have different dependency graphs and database schemas, and the API verifies `bookstore.profile` in the database on startup. Upgrading an existing project to organization requires forward migration per [Deployment Database Migrations](../data/migrations.md).

---

## 3. Generated Project Directory Structure

Using `pangolin new bookstore --template modular-monolith` as an example, the generated layout is:

```text
bookstore/
├── pangolin.json               # Project metadata (name, version, profile, realtime, modules)
├── runtime-manifest.json       # SHA-256 manifest for all managed files under framework/
├── go.mod / go.sum             # Pins matching panGOlin dependencies and points to ./framework
├── compose.yaml                # Local Docker Compose (postgres, idp, migrate, api)
├── Dockerfile / .dockerignore  # Multi-binary build (api, migrate, devidp)
├── README.md / PROFILE.md      # Project & active profile docs (--realtime also adds REALTIME.md)
├── cmd/
│   ├── api/main.go             # API entrypoint (checks schema & profile compatibility on startup)
│   ├── migrate/main.go         # Deployment-only migration entrypoint (supports --seed)
│   └── devidp/main.go          # Unauthenticated RS256 dev IdP for local use only (never use in prod)
├── deploy/init/001-roles.sql   # Least-privilege local DB roles (app / worker / owner)
├── foundation/                 # Platform foundation module: owns DB/UOW/Scope/Outbox and exports contracts
├── internal/
│   ├── app/                    # Root application module (HTTP routes, Drain Participant, migration wiring)
│   ├── domain/                 # Pure Go domain models and unit tests
│   ├── application/            # Use cases (using application.Runner and explicit transaction policies)
│   └── infrastructure/         # Repositories and SQL queries
├── modules/
│   └── registry.go             # CLI-managed UserRoot aggregation file (updated by pangolin module add)
├── contracts/runtime_test.go   # Generated project contract tests
└── framework/                  # Bundled runtime source matching CLI version (managed by pangolin upgrade)
```

---

## 4. End-to-End Setup and Startup Verification

The steps below show how to install the CLI, scaffold a project, run unit tests, start the stack with Docker Compose, and verify `/readyz`:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. Install the pangolin CLI (skip if already installed)
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0

# 2. Create the project from the target parent directory (optionally add --with organization or --realtime)
pangolin new bookstore --template modular-monolith
cd bookstore

# 3. Verify compilation and unit tests
go test ./...

# 4. Start via Docker Compose (PostgreSQL -> IdP -> migrate --seed -> API)
docker compose up -d --build --wait
(Invoke-WebRequest http://localhost:18281/readyz).StatusCode
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. Install the pangolin CLI (skip if already installed)
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0

# 2. Create the project from the target parent directory (optionally add --with organization or --realtime)
pangolin new bookstore --template modular-monolith
cd bookstore

# 3. Verify compilation and unit tests
go test ./...

# 4. Start via Docker Compose (PostgreSQL -> IdP -> migrate --seed -> API)
docker compose up -d --build --wait
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:18281/readyz
```

</TabItem>
</Tabs>

### Expected Output

- When `pangolin new` succeeds, it prints:
  ```text
  Created bookstore profile tenant-only runtime 0.10.0
  ```
  (With `--with organization`, it prints `Created bookstore-org profile organization-enabled runtime 0.10.0`.)
- The `/readyz` health check returns HTTP **`204`**.

### Running Multiple Generated Projects Simultaneously (Custom Ports)

By default, Compose binds local ports `15642` (PostgreSQL), `18280` (IdP), and `18281` (API). To run a second project (such as `bookstore-org`) at the same time, override those three port environment variables:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:PANGOLIN_PG_PORT = '15643'
$env:PANGOLIN_IDP_PORT = '18290'
$env:PANGOLIN_API_PORT = '18291'
docker compose up -d --build --wait
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
PANGOLIN_PG_PORT=15643 PANGOLIN_IDP_PORT=18290 PANGOLIN_API_PORT=18291 \
  docker compose up -d --build --wait
```

</TabItem>
</Tabs>

---

## 5. Common Errors and Remediation

| Error Message | Cause | Remediation |
|---|---|---|
| `project name must start with a lowercase letter and contain lowercase letters, digits, underscore or hyphen` | Name contains uppercase letters, invalid characters, starts with a digit, or exceeds 48 characters | Use a valid lowercase name (e.g., `my-store` or `bookstore_org`) |
| `unsupported template or module option` | `--template` is not `modular-monolith`, `--with` is not `organization`, or extra positional arguments were passed | Check flag spelling and make sure `NAME` precedes all flags |
| `target already exists; no files changed` | Target directory (or file with the same name) already exists | Choose a different name or move the existing directory; the CLI never overwrites existing paths |

## Next Step

Once your project builds and boots cleanly, learn how to add your first business module with **[Adding Modules: `pangolin module add`](cli-module.md)**.


---

## `v0.10.0` Options & Output

- **`--postgres-rls=enforced|app_only`**: Sets the project's default PostgreSQL RLS posture in `pangolin.json` and `foundation` (overridable via `PANGOLIN_POSTGRES_RLS_MODE`).
- **Standard `modules/books/` starter**: Moved out of `internal/{domain,application,infrastructure}` and removes hardcoded `CHECK(scope_kind='tenant')` constraints.
- **Four AI rule files & pre-commit hook**: Generates `AGENTS.md`, `CLAUDE.md`, `.github/copilot-instructions.md`, `.cursor/rules/pangolin.mdc`, and `.githooks/pre-commit` (calling `pangolin check`), refreshed automatically on `pangolin upgrade runtime`.
