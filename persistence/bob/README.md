# `persistence/bob`

Optional Go sub-module bridging [`github.com/stephenafamo/bob`](https://github.com/stephenafamo/bob) with panGOlin's `persistence/uow`, `persistence/database`, and `persistence/datafilter`.

- `bob.Executor` delegates all SQL calls to `database.Current(ctx)` (never a raw pool).
- `WriteGuardHook` enforces `uow.Check(ctx, true)` and marks `WithWriteQueryIntent(ctx)` so ReadOnly UOWs fail closed even on SQLite `RETURNING` queries.
- `ContextualOwnerMod`, `ContextualSoftDeleteMod`, and `ContextualFilterMod` attach trusted Owner isolation and `persistence/datafilter` scopes via bob's `ContextualMods`.

`RowLockGuardMod[Q]()` 用於帶列鎖（例如 `sm.ForUpdate()`）的 bob 查詢：要求目前 UOW 為 ReadWrite，並回傳帶寫入意圖的 context；把該 context 傳給 `bob.One`／`All`／`Cursor` 即會改走 `QueryWrite`。SQLite 不產生列鎖子句，此 guard 確保 ReadOnly UOW 不會在缺少寫入序列化的情況下靜默讀取。
