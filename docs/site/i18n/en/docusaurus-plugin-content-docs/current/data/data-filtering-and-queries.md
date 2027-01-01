---
title: Type-Safe DataFilter & Query Building
sidebar_label: DataFilter & Queries
description: Control soft-delete and custom business filters with generic persistence/datafilter, and build dialect-neutral queries, optimistic updates, and soft deletes with EntityMeta[T].
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

> **Prerequisite**: Read [Entity-First & Config-Driven Portability](entity-first.md) first for the `domain` capability interfaces, `database.EntityMeta[T]` overview, and `database.DialectFromConfig`. This page focuses on **DataFilter control** and **query/write builders**.

## 1. Generic `persistence/datafilter`

`persistence/datafilter` manages business filters over `kernel/ambient`'s immutable Copy-on-Write chain using **Go interface types as keys**, eliminating string typos and mismatched filter names:

```go
package catalog

import (
	"context"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
)

// Admin query: disable the soft-delete filter for a narrow scope, auto-restoring on return
func listIncludingDeleted(ctx context.Context, listFn func(context.Context) error) error {
	return datafilter.Disable[domain.SoftDeleteEntity](ctx, listFn)
}

// Custom business filter: define an interface—no string registry required
type ActiveOnly interface {
	IsActive() bool
}

func includeInactive(ctx context.Context, fn func(context.Context) error) error {
	return datafilter.Disable[ActiveOnly](ctx, fn)
}

func isActiveFilterOn(ctx context.Context) bool {
	return datafilter.IsEnabled[ActiveOnly](ctx)
}
```

- **Available APIs**: `IsEnabled[F](ctx)`, `Disable[F](ctx, fn)`, `Enable[F](ctx, fn)`, plus context-returning `WithDisabled[F](ctx)` and `WithEnabled[F](ctx)`.
- **Enabled by default**: Every business filter evaluates to enabled (`IsEnabled[F](ctx) == true`) unless explicitly disabled.
- **Security boundaries cannot be disabled**: Tenant/Scope isolation is never exposed as a `datafilter` key; attempting to disable `any`, `scope.ScopeRef`, or `database.Owner` fails closed with `ErrProtectedFilter`.

---

## 2. Fluent Query Building with `EntityMeta[T]`

Using the package-level `bookMeta` declared once at startup (see [Entity-First](entity-first.md#3-declare-databaseentitymetat-once)), compose queries with `Select`, `Where`, `OrderBy`, `Page`, and `Build(ctx, dialect)`:

- **Automatic soft-delete predicate**: Whenever `T` satisfies `domain.SoftDeleteEntity` and `datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)` is true, `deleted_at IS NULL` is injected automatically.
- **Sort allowlist**: `OrderBy` only accepts keys registered in `AllowedSorts`, preventing SQL injection.
- **Dialect-neutral output**: The same builder renders valid PostgreSQL, MySQL, or SQLite SQL based on the injected `dialect`.

```go
package catalog

import (
	"context"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type Book struct {
	ID     string
	Title  string
	Status string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

var bookMeta = database.MustEntityMeta[*Book](database.EntityConfig{
	Table:        "books",
	Alias:        "b",
	AllowedSorts: map[string]string{"title": "title"},
})

func buildListBooksSQL(ctx context.Context, dialect database.Dialect, status string) (string, []any, error) {
	return bookMeta.Select("id", "title", "version").
		Where(func(w *database.WhereBuilder) {
			w.Eq("status", status)
		}).
		OrderBy("title", false).
		Page(20, 0).
		Build(ctx, dialect)
}

func buildCountBooksSQL(ctx context.Context, dialect database.Dialect, status string) (string, []any, error) {
	return bookMeta.BuildCount(ctx, dialect, func(w *database.WhereBuilder) {
		w.Eq("status", status)
	})
}
```

---

## 3. Insert, Optimistic Update & Soft-Delete Builders

`EntityMeta[T]` also provides dialect-neutral write builders:

- **`BuildInsert(dialect, cols, vals)`** / **`BuildInsertIgnore(dialect, cols, vals)`**: Generates standard inserts or engine-specific idempotent inserts (`ON CONFLICT DO NOTHING` / `INSERT IGNORE` / `INSERT OR IGNORE`).
- **`BuildOptimisticUpdate(ctx, dialect, sets, whereFn, expectedVersion)`**: For `domain.VersionedEntity`, rejects `expectedVersion <= 0` (`domain.ErrInvalidVersion`), appends `WHERE version = ?`, and increments `version = version + 1`.
- **`BuildSoftDelete(ctx, dialect, whereFn, deletedAt, deletedBy)`**: Stamps UTC `deleted_at` and `deleted_by` only on rows not already soft-deleted.

---

## 4. Bounded Offset & Keyset Cursor Pagination

- `QuerySpec` and `EntityMeta[T]` enforce `DefaultMaxOffset = 10000` (configurable via `MaxOffset`). Use lexicographic keyset continuation for deep pages via `WhereBuilder.KeysetAfter(bounds...)` or `EntitySelect.After(bounds...)`.
- `KeysetAfter` is mutually exclusive with `Offset > 0`, must match the leading `OrderBy` prefix, and checks `AllowedSorts`; `time.Time` values convert automatically via `TimestampParam` for consistent PG/MySQL/SQLite ordering.
- See [Unified Paging, Keyset SQL & Typed Query DTOs](paging-and-dto.md) for the full contract, cursor replay protection, zero-reflection mapping, and `TypedQueryEndpoint`.
