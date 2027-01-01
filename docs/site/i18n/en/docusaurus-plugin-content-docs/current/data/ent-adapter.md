---
title: Optional persistence/ent Adapter
sidebar_label: Ent Adapter
description: Independent Go sub-module bridging Ent SQL clients to panGOlin UOW and database.Dialect with strict transaction boundaries and read/write routing.
---

:::tip[New in v0.9.0]
This page documents the independent Go sub-module **`github.com/pangolin-framework/pangolin/persistence/ent`** introduced in **v0.9.0** (not part of the default `pangolin new` core dependencies; tested with Ent `v0.14.6`).
:::

## Installing the Sub-Module

`persistence/ent` has its own `go.mod` so `entgo.io/ent` stays isolated from the core `github.com/pangolin-framework/pangolin` module. Install it only when your application uses Ent (using the latest published release tag):

```bash
go get github.com/pangolin-framework/pangolin/persistence/ent@v0.11.1
```

## Core Contracts & UOW Boundaries

- **Stateless shared driver**: Construct `*adapter.Driver` via `adapter.NewDriver(resource.Dialect())` (alias `persistence/ent` as `adapter` to avoid colliding with your generated `ent` client package). Supports **PostgreSQL, MySQL, and SQLite**. `NewDriver` never opens a connection, and `Close()` never closes the pool.
- **Mandatory UOW boundary**: Always pass the `Within` callback's `context.Context` to queries, writes, and `client.Tx(ctx)`. Calling any operation outside a UOW returns `UOW_REQUIRED`.
- **`Required` transaction semantics**: `client.Tx(ctx)` joins the active transactional UOW. Inner `Commit()` never commits the root transaction, and inner `Rollback()` marks the root rollback-only. Savepoints are not provided; never reuse a transaction across UOWs or goroutines.
- **Read/write intent routing**: Standard single Ent `SELECT` statements route to `Executor.Query`. `RETURNING`, CTEs, locking reads (`FOR UPDATE`, `FOR SHARE`, `FOR NO KEY UPDATE`, `FOR KEY SHARE`, `LOCK IN SHARE MODE`), and unknown SQL forms conservatively route to `Executor.QueryWrite` (requiring a writable UOW). MySQL auto-increment IDs come from the `Exec` result.
- **Column metadata & cursors**: The built-in cursor implements `database.ColumnRows.Columns()`. `database.ColumnTypeRows` is optional (native `pgx` does not expose `database/sql` column types and returns `ErrMetadata`). Always close rows and check `Err()`.

> **Usage boundary**: `readQuery` targets trusted Ent-generated SQL and is not a SQL sandbox. For complex handwritten SQL, use `database.Current(ctx)` with explicit read/write intent. On SQLite, when an ancestor UOW on the same pool has already written, a writable `RequiresNew` returns `UOW_SQLITE_WRITER_CONFLICT`; use `Required` when shared rollback is needed. Run schema migrations separately during deployment.

## Usage

The snippet below assumes your application generated an `ent` client containing an `Item` entity with a `label` field:

```go
// docs:no-compile
package main

import (
	"context"

	adapter "github.com/pangolin-framework/pangolin/persistence/ent"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	// "example.com/myapp/ent" // your generated Ent client package
)

func runWithEnt(ctx context.Context, bound context.Context, resource database.Resource, manager uow.UnitOfWorkManager) error {
	drv, err := adapter.NewDriver(resource.Dialect())
	if err != nil {
		return err
	}
	client := ent.NewClient(ent.Driver(drv))
	defer client.Close()

	return manager.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		item, err := client.Item.Create().SetLabel("book").Save(txCtx)
		if err != nil {
			return err
		}
		_, err = client.Item.Get(txCtx, item.ID)
		return err
	})
}
```

## Next Steps

- Compare neutral data access and other database adapters: **[Neutral Data Access & Database Choice](database.md)** and **[Bob Adapter](bob-adapter.md)**.
- Review transaction propagation (`Required` / `RequiresNew`) and completion hooks: **[Transactions & Unit of Work](unit-of-work.md)**.
