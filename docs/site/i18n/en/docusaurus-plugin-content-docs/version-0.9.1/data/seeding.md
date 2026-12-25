---
title: Data Seeding & pangolin seed
sidebar_label: Data Seeding
description: Run multi-tenant, Module-DAG-ordered idempotent data seeds with persistence/seed, seed.EnsureEntities, and the pangolin seed CLI.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

> **Prerequisite**: `persistence/seed` builds on [Entity-First & Config-Driven Portability](entity-first.md)—seed contributors operate on strongly-typed Domain Entities and Repository Ports rather than dialect-specific raw SQL (enforced by `archguard`'s `SEED_NO_DIALECT_SQL` rule).

## 1. Execution Lifecycle & Built-in Guards

- **Module DAG Topological Order**: `seed.Runner` orders `seed.Contributor` registrations using `kernel/module.Plan`, guaranteeing foundational module seeds run before dependent modules.
- **Multi-Tenant Isolation & Controlled `ScopeRef`**: For each target tenant, `seed.Runner` detaches the parent context (`uow.Detach`), binds the tenant's `ScopeRef` via a trusted `ScopeBinder`, and runs inside an isolated `ReadWrite` UOW.
- **Idempotent `seed.EnsureEntities[T, K]`**:
  1. Validates `domain.Validatable` and `domain.VersionedEntity` (rejecting uninitialized `Version <= 0`) before insert.
  2. For `domain.SoftDeleteEntity`, automatically performs existence checks under `datafilter.Disable[domain.SoftDeleteEntity]` so admin-deleted default records neither collide on unique keys nor get silently resurrected (pass `seed.WithRestoreSoftDeleted` to opt into restoration).
  3. Treats concurrent duplicate races uniformly via `database.IsUniqueViolation(err)` across PostgreSQL, MySQL, and SQLite.

## 2. Usage Example

```go
package catalog

import (
	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

type Category struct {
	Code string
	Name string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func registerCatalogSeed(
	runner *seed.Runner,
	repo seed.EntityStore[*Category, string],
) error {
	return runner.Register(seed.Contributor{
		Name:   "catalog.default-categories",
		Module: "catalog",
		Seed: func(sctx seed.Context) error {
			general := &Category{Code: "general", Name: "General"}
			domain.StampNewVersion(&general.Versioned)
			if err := domain.StampCreated(&general.Audited, sctx.Now(), "system"); err != nil {
				return err
			}
			_, err := seed.EnsureEntities(
				sctx.Context(),
				repo,
				[]*Category{general},
				func(c *Category) string { return c.Code },
			)
			return err
		},
	})
}

func newSeedRunner(plan module.Plan, binder seed.ScopeBinder, mgr uow.UnitOfWorkManager, dialect database.Dialect) *seed.Runner {
	return seed.NewRunner(seed.Options{
		Plan:    &plan,
		Binder:  binder,
		UOW:     mgr,
		Dialect: dialect,
	})
}
```

## 3. CLI: `pangolin seed`

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

- `--dry-run`: Reads the module graph from `pangolin.json` and prints the topological seed plan and target tenants without modifying the database.
- `--tenant`: One or more comma-separated tenant IDs (defaults to `host`).
- `--module`: Run contributors belonging to a single module.
- Non-`--dry-run` invocations delegate execution to `go run ./cmd/seed`.
