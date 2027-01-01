---
title: Optional persistence/bob Adapter
sidebar_label: Bob Adapter
description: Independent Go sub-module integrating stephenafamo/bob with panGOlin UOW, database.Executor, WriteGuardHook, and ContextualMods.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

For single-database business applications (especially PostgreSQL) that want composable `QueryMod` queries similar to `IQueryable` without bypassing panGOlin's Unit of Work or filter invariants, use the optional Go sub-module **`github.com/pangolin-framework/pangolin/persistence/bob`**:

> **Dependency Isolation Principle**: `persistence/bob` has its own `go.mod`. Neither core `github.com/pangolin-framework/pangolin` nor the default `pangolin new` scaffold imports `stephenafamo/bob`.

```bash
go get github.com/pangolin-framework/pangolin/persistence/bob@v0.11.1
```

## Core Capabilities

1. **`bob.Executor` Bridges `database.Current(ctx)`**:
   - `pangobob.Executor{}` holds zero DB connection or transaction state and can be shared safely as a Singleton.
   - Every `ExecContext` / `QueryContext` runs through `database.Current(ctx)`, enforcing the active UOW lifecycle.
2. **`WriteGuardHook` Enforces SQLite ReadOnly Write Protection**:
   - Attach to `bob` table Insert / Update / Delete hooks to call `uow.Check(ctx, true)` and mark `WithWriteQueryIntent(ctx)` before sending SQL, ensuring `RETURNING` write queries route through `database.Executor.QueryWrite`.
3. **`ContextualMods` Prevent Owner and DataFilter Escapes**:
   - `ContextualOwnerMod`: automatically binds trusted tenant and scope predicates from `database.CurrentOwner(ctx)`.
   - `ContextualSoftDeleteMod`: automatically applies `deleted_at IS NULL` based on `datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)`.
   - `ContextualFilterMod[F, Q]`: mounts custom typed business filters.

## Usage

```go
package catalog

import (
	"context"

	pangobob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func runWithBob(ctx context.Context, mgr uow.UnitOfWorkManager) error {
	exec := pangobob.Executor{}
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		wCtx, err := pangobob.WriteGuardHook(txCtx, exec, struct{}{})
		if err != nil {
			return err
		}
		_, err = exec.ExecContext(wCtx, "UPDATE books SET title = $1 WHERE id = $2", "Updated", "b1")
		return err
	})
}
```
