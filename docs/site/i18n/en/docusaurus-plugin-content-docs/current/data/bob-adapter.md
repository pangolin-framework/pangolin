---
title: Optional persistence/bob Adapter
sidebar_label: Bob Adapter
description: Independent Go sub-module integrating stephenafamo/bob with panGOlin UOW, database.Executor, WriteGuardHook, and ContextualMods.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

For single-database business applications that want composable `QueryMod` queries without bypassing panGOlin's UOW or filter invariants, use the optional sub-module **`github.com/pangolin-framework/pangolin/persistence/bob`**:

```bash
go get github.com/pangolin-framework/pangolin/persistence/bob@v0.10.0
```

- Isolated in its own `go.mod` so core panGOlin stays dependency-minimal.
- `Executor` routes all queries through `database.Current(ctx)` (never a raw pool).
- `WriteGuardHook` enforces `uow.Check(ctx, true)` and marks `WithWriteQueryIntent(ctx)` so ReadOnly UOWs fail closed even on SQLite `RETURNING` queries.
- `ContextualOwnerMod`, `ContextualSoftDeleteMod` (bound to `datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)`), and `ContextualFilterMod[F, Q]` enforce owner isolation and typed `persistence/datafilter` scopes automatically.
