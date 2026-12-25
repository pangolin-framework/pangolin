---
title: Entity-First & Config-Driven Portability
sidebar_label: Entity-First
description: Understand panGOlin v0.10.0's core data design principle—building one codebase that deploys across PostgreSQL, MySQL, and SQLite via zero-dependency domain interfaces, EntityMeta[T], and DialectFromConfig.
---

:::tip[New in v0.2.0]
This page introduces a core design principle and capability added in **v0.2.0** (not available in `v0.1.0`).
:::

One of the biggest long-term pain points in enterprise Go applications is hardcoding SQL dialect specifics (PostgreSQL `$1` and `ON CONFLICT`, MySQL `` `...` `` and `INSERT IGNORE`, SQLite `INSERT OR IGNORE`) across services, repositories, and seed scripts. Whenever a customer requires a different database engine, teams end up rewriting queries and accidentally introducing soft-delete or optimistic-locking gaps.

`v0.2.0` establishes **Entity-First, Configuration-Driven Database Portability** on top of `persistence/database`:

> **Business code, Repositories, and Seeders operate strictly on strongly-typed Domain Entities and capability interfaces—never dialect-specific raw SQL. Without changing a single line of code, the same compiled enterprise application can switch engines purely via configuration (e.g., `database.driver = postgres | mysql | sqlite`).**

---

## 1. Layered Collaboration Model

```text
Domain Layer (zero external dependencies)
  └─ Structs embed domain.Audited / domain.SoftDeletable / domain.Versioned
     + optional domain.Validatable
         │  Automatically satisfies AuditedEntity / SoftDeleteEntity / VersionedEntity
         ▼
Metadata Bridge (inspected once at init, zero per-row reflection)
  └─ database.MustEntityMeta[*Book](...)
     + database.DialectFromConfig(cfg, "database.driver")
         │  Drives placeholders, identifier quoting, INSERT IGNORE syntax & filter/version guards
         ▼
Downstream Modules Wire Automatically (no duplicated boilerplate)
  ├─ persistence/datafilter  → Generic type-keyed filters (SoftDeleteEntity / custom interfaces)
  ├─ persistence/database    → Select / BuildCount / BuildInsert / BuildOptimisticUpdate / BuildSoftDelete
  ├─ persistence/seed        → seed.EnsureEntities[T, K] (validates invariants & soft-delete-aware lookup)
  ├─ persistence/bob         → Optional QueryMod bridge (ContextualSoftDeleteMod, etc.)
  └─ tools/archguard         → Static guardrails (SEED_NO_DIALECT_SQL, DATAFILTER_SOFT_DELETE_ESCAPE)
```

---

## 2. Zero-Dependency `domain` Mixins & Entity Capability Interfaces

The `domain` package depends only on the Go standard library. Embedding its standard mixins makes your entity **automatically satisfy the corresponding capability interfaces**, enabling compile-time and type-level coordination across `datafilter`, `EntityMeta[T]`, `seed`, and `bob`:

| Embedded Mixin | Satisfied Interface | Built-in Invariants | Automatic Downstream Behavior |
|---|---|---|---|
| `domain.Audited` | `domain.AuditedEntity` | `CreatedAt` / `CreatedBy` / `UpdatedAt` / `UpdatedBy`; normalizes to UTC and rejects zero timestamps | `domain.StampCreated` / `StampUpdated` |
| `domain.SoftDeletable` | `domain.SoftDeleteEntity` | `DeletedAt` / `DeletedBy` (`IsDeleted`, `StampDeleted`, `StampRestored`) | `EntityMeta[T]` queries append `deleted_at IS NULL`; toggleable via `datafilter.Disable[domain.SoftDeleteEntity]`; `seed.EnsureEntities` bypasses soft-delete during existence checks to avoid resurrecting admin-deleted rows |
| `domain.Versioned` | `domain.VersionedEntity` | `Version int64` starts at `InitialVersion = 1`; rejects `expected <= 0` (`ErrInvalidVersion`) | `EntityMeta[T].BuildOptimisticUpdate` enforces version checks and increments; `seed.EnsureEntities` rejects uninitialized `Version <= 0` |
| *(custom method)* | `domain.Validatable` | Implements `Validate() error` | Automatically invoked before persistence and `seed.EnsureEntities` inserts |

```go
package catalog

import (
	"errors"

	"github.com/pangolin-framework/pangolin/domain"
)

type Book struct {
	ID     string
	Title  string
	Status string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func (b *Book) Validate() error {
	if b.Title == "" {
		return errors.New("catalog: book title is required")
	}
	return nil
}
```

---

## 3. Declare `database.EntityMeta[T]` Once

Declare an immutable `EntityMeta[T]` once at the repository package level:

- Uses `reflect.TypeFor[T]()` **once at startup** to detect `domain.SoftDeleteEntity` and `domain.VersionedEntity`.
- **Zero per-row reflection at runtime**: SQL generation uses cached capability flags and explicit column arguments, preserving idiomatic Go speed and type safety.

```go
package catalog

import "github.com/pangolin-framework/pangolin/persistence/database"

var bookMeta = database.MustEntityMeta[*Book](database.EntityConfig{
	Table:        "books",
	Alias:        "b",
	AllowedSorts: map[string]string{"title": "title", "created_at": "created_at"},
})
```

---

## 4. Config-Driven Switching Across Three SQL Engines

Business logic and repositories depend only on the neutral `database.Dialect` interface. Resolve the engine once at the composition root via `database.DialectFromConfig(cfg, "database.driver")`:

| Config (`database.driver`) | Engine | Placeholders | Identifier Quoting | Idempotent Insert (`BuildInsertIgnore`) | Unique Violation Detection |
|---|---|---|---|---|---|
| `postgres` / `postgresql` / `pgx` | PostgreSQL | `$1, $2` | `"col"` | `INSERT INTO ... ON CONFLICT DO NOTHING` | `database.IsUniqueViolation(err)` (SQLSTATE `23505`) |
| `mysql` / `mariadb` | MySQL | `?, ?` | `` `col` `` | `INSERT IGNORE INTO ...` | `database.IsUniqueViolation(err)` (Error `1062`) |
| `sqlite` / `sqlite3` | SQLite | `?, ?` | `` `col` `` | `INSERT OR IGNORE INTO ...` | `database.IsUniqueViolation(err)` (SQLite `2067` / `1555`) |

```go
package app

import (
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func resolveDialect(cfg config.Reader) (database.Dialect, error) {
	// Change only config or env (e.g., APP_DATABASE__DRIVER=mysql)
	// to switch SQL engines without recompiling or editing business code.
	return database.DialectFromConfig(cfg, "database.driver")
}
```

> **Real-Database Verification Discipline**: Within panGOlin, database and portability changes are never accepted on SQL-string unit tests alone—they are verified with live integration tests against real **PostgreSQL, MySQL, and SQLite** instances (see `TestRealThreeDatabasesFullPlatformPortability` in `tests/portability/platform_integration_test.go` and `TestRealThreeDatabasesConfigDrivenPortability` in `persistence/seed/portability_integration_test.go`).

---

## 5. Full-Platform Three-Engine Neutralization Matrix

Beyond business-layer `EntityMeta[T]`, `persistence/datafilter`, and `persistence/seed`, `v0.2.0` neutralizes the full panGOlin platform infrastructure stack across **PostgreSQL, MySQL, and SQLite** via `database.Dialect`, `Dialect.Table(schema, table)`, and per-package `MigrationsFor(engine)` (all verified against live instances of all three engines):

| Platform Module | Neutral 3-Engine Entrypoint | Multi-Engine Migrations | PostgreSQL-Specialized API (Preserved) |
|---|---|---|---|
| **Migrations** | `migration.New(db, dialect, ...)` | `migration.ScopeMigrationsFor(engine)` | `migration.NewPostgres` |
| **Tenant Authority** | `tenancy/database.Authority` | `tenancy/database.MigrationsFor(engine)` | `tenancy/postgres.Authority` |
| **Transactional Audit** | `audit.NewRecorder(dialect)` | `audit.MigrationsFor(engine)` | `audit.Recorder{}` (defaults to PG) |
| **Idempotency** | `idempotency.New(Config{Dialect: dialect}, ...)` | `idempotency.MigrationsFor(engine)` | `Config{}` (defaults to PG) |
| **Outbox / Inbox Events** | `events/database.NewStore` + `events/database.Resource` | `events/database.MigrationsFor(engine)` | `events/postgres.NewBoundedStore` (PG GUC permit slots) |
| **Durable Jobs** | `platform/jobs/database.NewStore` | `platform/jobs/database.MigrationsFor(engine)` | `platform/jobs/postgres.NewStore` (PG GUC permit slots) |
| **Organization (Optional)** | `organization.StoreOptions{AuthorityDB, Dialect}` | `organization.MigrationsFor(engine)` | `StoreOptions{AuthorityPool}` (PG FORCE RLS & trigger) |

> **Schema & Truthful Capabilities**:
> - PostgreSQL preserves multi-schema naming (e.g., `"pangolin_events"."outbox"`) and `FORCE RLS`; MySQL and SQLite automatically map via `Dialect.Table` to single-database flat table names (e.g., `` `pangolin_events_outbox` ``), avoiding extra `CREATE DATABASE` or `ATTACH` privileges.
> - Engine-level guarantee differences (such as no native `FORCE RLS` on MySQL/SQLite or no per-transaction read-only mode on SQLite) are always checked explicitly at startup through `database.Admit` and never silently downgraded.

---

## 6. Where Each Downstream Guide Picks Up

With the Entity-First foundation in place, each follow-up chapter focuses strictly on its own API and workflow:

- **[Type-Safe DataFilter & Query Building](data-filtering-and-queries.md)**: Generic `persistence/datafilter` (custom filters and security boundaries) plus `EntityMeta[T]` queries, optimistic updates, and soft deletes.
- **[Data Seeding & `pangolin seed`](seeding.md)**: DAG-ordered, multi-tenant idempotent seeding with `seed.EnsureEntities[T, K]` and `seed.Runner`.
- **[Optional `persistence/bob` Adapter](bob-adapter.md)**: Using `stephenafamo/bob` `QueryMod`s in single-engine apps while keeping `ContextualMods` owner and filter enforcement.
- **[Architecture Guardrails (`archguard`) & Anti-Patterns](../reference/archguard-and-anti-patterns.md)**: Enforcing `SEED_NO_DIALECT_SQL` and `DATAFILTER_SOFT_DELETE_ESCAPE` automatically in `go test`.

:::tip[New in v0.9.0]

When projecting an entity, check its ID, version, tenant, scope and business fields individually. A constructor for new entities may reset the version. See [price snapshots](value-objects.md). Run the [Bookstore snapshot example](../domain/snapshots.md) to see how rollback affects in-memory state.

:::
