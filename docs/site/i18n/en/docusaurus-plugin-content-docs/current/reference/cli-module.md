---
title: "Adding Modules: pangolin module add"
sidebar_label: module add
description: Add a minimal skeleton or --preset service vertical slice with pangolin module add, and understand --depends translation, UserRoot aggregation, and constructor injection rules.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

`pangolin module add` adds a new business module to an existing panGOlin-generated project, atomically updating `modules/registry.go` (`UserRoot` aggregation) and `pangolin.json` via staging.

> **Working Directory Reminder**: Run all commands on this page from the **generated project root directory**.

---

## 1. Syntax and Flags

```text
pangolin module add NAME [--depends persistence,authorization] [--preset service|crud|scope] [--kind SCOPE_KIND] [--parent PARENT_KIND] [--authority local|external]
```

| Argument / Flag | Required | Default | Description |
|---|---|---|---|
| `NAME` | Yes (must precede flags) | None | Module package name. Must match `^[a-z][a-z0-9_]{0,47}$`, cannot be a Go keyword or `main`, and cannot duplicate an existing module |
| `--depends` | No | Empty | Comma-separated list of module dependencies (e.g., `persistence,authorization`, `organization`, `realtime`, or another registered user module) |
| `--preset` | No | Empty (minimal skeleton) | Pass `service` for a service vertical slice, `crud` for a full compliant CRUD vertical slice, or `scope` for a declarative custom scope hierarchy module (using `security/scope/hierarchy` and optional `persistence/scopecatalog`, coexisting safely with `modules/organization`); unknown presets are rejected |
| `--kind` | No | Derived from `NAME` | `--preset scope` only: specifies the declarative or external `ScopeKind` name (e.g., `git.repo`) |
| `--parent` | No | `tenant` | `--preset scope` only: specifies the parent scope kind (e.g., `tenant`) |
| `--authority` | No | `local` | `--preset scope` only: selects `local` (local catalog) or `external` (Mode C external authority via `security/scope/external`) |

---

## 2. Minimal Skeleton vs. `--preset service` Vertical Slice

| Comparison | Omit `--preset` (Default Minimal Skeleton) | `--preset service` (Recommended Vertical Slice) |
|---|---|---|
| **Generated Files** | `modules/<name>/module.go`<br/>`modules/<name>/README.md` | `modules/<name>/module.go`<br/>`modules/<name>/application/contracts.go`<br/>`modules/<name>/application/service.go`<br/>`modules/<name>/application/service_test.go`<br/>`modules/<name>/README.md` |
| **DI & Dependency Declaration** | Generates `Module`, `PreConfigure`, and `Configure` stubs; adds `DependsOn()` entries if `--depends` is specified | Automatically depends on `foundation.Module`, registers `application.NewService` via `module.AddSingleton(b.Services(), application.NewService)` in `Configure`, and verifies wiring via `module.Resolve[*application.Service]` in `Start` |
| **Constructor Injection & Policy** | Left for manual implementation | Generates public `application.Contract` and `application.Service` with typed constructor injection of `uow.UnitOfWorkManager` and `foundation.ScopeAccess`, demonstrating read-only `frameworkapplication.QueryResult` and `ErrUnavailable` handling |
| **Out-of-the-Box Tests** | Project compiles | Includes `TestServiceStatus` (happy path, canceled context, and uninitialized dependency cases), so `go test ./...` passes immediately |

### `--preset crud` (Supported Since `v0.10.0`)

Passing `--preset crud --depends persistence,authorization` generates a compliant CRUD vertical slice without `isAdmin` bypasses or hardcoded `CHECK(scope_kind='tenant')` constraints (see details below). Unknown presets (such as `--preset unknown`) are rejected immediately without modifying any files.

### `--preset scope` (Supported Since `v0.11.0`)

Passing `--preset scope --depends persistence,authorization` generates a declarative custom `ScopeKind` module backed by `security/scope/hierarchy` (with optional PostgreSQL `persistence/scopecatalog` support), ready for parent-edge declarations, `private`/`internal`/`public` visibility, and slug-based routing while coexisting safely with `modules/organization`. See [Resource Scopes](../security/resource-scopes.md).

---

## 3. Valid `--depends` Candidates and Type Dependency Translation

`--depends` only accepts **valid, active** dependency candidates in the current project profile, and the CLI translates them into compile-time `module.Ref` type dependencies:

| `--depends` Candidate | Availability | Translated Go `DependsOn()` Type Dependency |
|---|---|---|
| `persistence` | All profiles | `module.Of[foundation.Module]()` |
| `authorization` | All profiles | `module.Of[foundation.Module]()` |
| `organization` | `--with organization` projects only | `module.Of[foundation.Module]()` |
| `realtime` | `--realtime` projects only | `module.Of[realtime.Module]()` (allows injecting `realtime.Publisher` in constructors) |
| Another user module (e.g., `catalog`) | Already registered via `module add` and does not form a cycle | `module.Of[m_catalog.Module]()` |

### Why Is `--depends bookstore` Rejected?

`bookstore` is the generated project's built-in sample business module, not a platform foundation layer. If new modules depended on `bookstore`, removing or replacing the sample code later would break application wiring. The CLI therefore blocks `--depends bookstore` and lists all valid candidates for the current profile.

---

## 4. `UserRoot` Aggregation and Constructor Injection

Startup wiring in a generated project is organized into three layers:

```text
internal/app (rootApplication root module)    <-- Owns HTTP routes, Drain Participant, and startup compatibility checks
   ├─ foundation.Module / foundation.Profile  <-- Platform layer: owns DB/UOW/Scope/Outbox and exports contracts
   └─ modules/registry.go (UserRoot)          <-- Aggregates all business modules added via pangolin module add
```

Each successful `pangolin module add` regenerates `modules/registry.go` to add your new module type to `UserRoot.DependsOn()`. As a result, you never have to edit `internal/app` just to bring a new module into the startup plan.

Inside your business module (for example `modules/catalog/application/service.go` generated by `--preset service`), simply declare the platform contracts you need in a **standard Go constructor**:

```go
type Service struct {
	units  uow.UnitOfWorkManager
	scopes foundation.ScopeAccess
}

func NewService(units uow.UnitOfWorkManager, scopes foundation.ScopeAccess) *Service {
	return &Service{units: units, scopes: scopes}
}
```

And register it in `modules/catalog/module.go` under `Configure`:

```go
func (m *Module) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), application.NewService)
}
```

> **Important**: `modules/registry.go` is automatically maintained by the CLI. If you edit `modules/registry.go` manually, subsequent `pangolin module add` calls will protect your edits and refuse to overwrite it (`module registry was edited; existing files preserved`).

---

## 5. Dual-Environment Examples and Expected Output

Run these commands from the generated project root:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. Add a catalog module with a full vertical slice and unit tests
pangolin module add catalog --depends persistence,authorization --preset service

# 2. Add a minimal pricing skeleton depending on catalog
pangolin module add pricing --depends catalog

# 3. Verify compilation and all unit tests pass
go test ./...
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. Add a catalog module with a full vertical slice and unit tests
pangolin module add catalog --depends persistence,authorization --preset service

# 2. Add a minimal pricing skeleton depending on catalog
pangolin module add pricing --depends catalog

# 3. Verify compilation and all unit tests pass
go test ./...
```

</TabItem>
</Tabs>

### Expected Output

```text
Generated catalog preset service
Generated pricing preset skeleton
```

Running `go test ./...` afterward should pass completely.

---

## 6. Common Errors and Safety Guards

| Error Message | Cause | Remediation |
|---|---|---|
| `module already registered` / `module directory already exists` | `pangolin.json` already lists the module or `modules/<name>` exists | Use a different module name; the CLI never overwrites existing modules |
| `dependency path <name> -> bookstore: ...` | Attempted to depend on the `bookstore` sample module | Depend on `persistence`, `authorization`, `organization`, `realtime`, or another user-created module instead |
| `dependency path <name> -> <dep>: missing module; valid candidates: ...` | The requested dependency is not registered yet or is unavailable in the active profile (e.g., `organization` under `tenant-only`) | Update `--depends` using the `valid candidates` listed in the error |
| `module registry was edited; existing files preserved` | `modules/registry.go` differs from what `pangolin.json` produces (manually edited) | Restore `modules/registry.go` to the CLI-generated format, or continue maintaining module wiring manually |
| `module generation already in progress; project files preserved` | The `.pangolin-module.lock` concurrency lock file exists in the project root | Wait for the other CLI command to finish; if an earlier run crashed, inspect and remove the stale lock file manually |
| `unsupported preset "<name>": only "service", "crud", or "scope" is supported; no files changed` | Unsupported unknown preset value was supplied | Use `--preset service`, `--preset crud`, `--preset scope`, or omit `--preset` |

---

## `v0.10.0`: `--preset crud` Full Vertical Slice

Starting in `v0.10.0`, `pangolin module add <name> --preset crud --depends persistence,authorization` is implemented:

- Generates `module.go` (exporting only `contracts.Service`), `permissions.go` (`read`/`create`/`update`/`update.any`/`delete`/`delete.any` auto-registered in `foundation`), `contracts/contracts.go`, and `domain/<name>.go` (`Audited` + `Versioned`).
- Generates dialect-neutral `infrastructure/repository.go` (with `EntityMeta` keyset `ListPage`, `MaxLimit: 101`), `application/service.go` (dual-permission `ResourcePolicy`, `paging.Config`/`MapPage`, no `isAdmin`), and `http/routes.go` (`GET /<name>` via `TypedQueryEndpoint`, `WithPermission`, and `Idempotency-Key` on writes).
- Generates `migrations/<5000xxx>_<name>.sql` (without `CHECK(scope_kind='tenant')`) and `module_test.go` using real SQLite via `pangolintest` and `idempotency.Store`, verifying offset/keyset cursor traversal, `NamePrefix` filtering, and cross-tenant cursor replay rejection.

---

## `--preset scope --authority external` (Mode C External Authority)

For Git Forge, Kubernetes, or IAM-backed dynamic scopes, scaffold a Mode C module:

```bash
pangolin module add gitrepo --preset scope --kind git.repo --parent tenant --authority external
```

Both generated profiles register `git.repo`, its parent edge and the kind-specific permissions `git.repo.read`, `git.repo.write` and `git.repo.manage` before sealing the registry. Implement `FetchAuthority` in `authority.go` and seed `DefaultRoleTemplates(tenantID)` and grants for each tenant. No grants are created automatically. The stub returns `scope.ErrAuthorityUnavailable`. Existing projects need the updated foundation `RegisterModuleScopes` hook and registry construction code.

## Next Steps

- Create and apply database migrations for your new module: **[Database Migrations: `pangolin migrate`](cli-migrate-doctor.md)**.
- Run offline and live environment checks: **[Environment Diagnostics: `pangolin doctor`](cli-doctor.md)**.
