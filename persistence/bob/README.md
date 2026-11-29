# `persistence/bob`

Optional Go sub-module bridging [`github.com/stephenafamo/bob`](https://github.com/stephenafamo/bob) with panGOlin's `persistence/uow`, `persistence/database`, and `persistence/datafilter`.

- `bob.Executor` delegates all SQL calls to `database.Current(ctx)` (never a raw pool).
- `WriteGuardHook` enforces `uow.Check(ctx, true)` and marks `WithWriteQueryIntent(ctx)` so ReadOnly UOWs fail closed even on SQLite `RETURNING` queries.
- `ContextualOwnerMod`, `ContextualSoftDeleteMod`, and `ContextualFilterMod` attach trusted Owner isolation and `persistence/datafilter` scopes via bob's `ContextualMods`.
