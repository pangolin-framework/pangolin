# PostgreSQL：受控 pgx Executor

一般資料存取的公開 Port 見 [persistence/database](../database/README.md)。本套件保留 PostgreSQL 的 pgx／RLS Adapter 責任；MySQL 與 SQLite 各有獨立 Adapter，UOW 與業務 Repository Port 不以 PostgreSQL 命名。

此套件實作 [UOW Resource](../uow/README.md)，不向 Application 暴露 Pool、Tx、Begin 或 Commit。Application 只依賴 Repository Port；Infrastructure Adapter 才能 import 本套件。實作見 [resource.go](resource.go)。

`&postgres.Resource{Pool: pool}` 交給 `uow.NewManager`。Pool 由組裝端／DI Factory 擁有並最終關閉；Resource 只管理每次 Within 取得的交易。Begin 驗證可信完整 Scope binding，以明示隔離級別及 ReadOnly 或 ReadWrite 開交易，並使用 `set_config(..., true)` 安裝 transaction-local tenant 與完整 Scope owner。

```go
executor, owner, err := postgres.CurrentWithScope(work, true) // 一步驗證並取得可寫 Executor 與可信 ScopeRef
if err != nil { return err }
_, err = executor.Exec(work, query, owner.TenantID, owner.Kind, owner.ID, args...)
return postgres.MapError(err) // pgx.ErrNoRows -> database.ErrNoRows；23505 -> database.ErrConflict（保留原 cause）
```

`Current(work, false)`／`CurrentWithScope(work, false)` 用於讀取；`IsUniqueViolation(err)` 檢查 SQLSTATE `23505`，`MapError(err)` 將 `pgx.ErrNoRows` 與 `23505` 包裝為中立 `database.ErrNoRows`／`database.ErrConflict` 並保留原 driver cause。GetBook 等 sqlc QueryRow 呼叫也必須傳同一個 work。Exec 一律要求可寫 Scope；沒有 Scope、已結束 context、不同 context 或平行 SQL 都拒絕。QueryRow 直到 Scan 完成才釋放占用，包含延遲錯誤；Repository 必須呼叫 Scan。寫入 RETURNING 的 QueryRow／Query 需以 Current(work,true) 取得 Executor。Commit 前檢查未消耗的 row。Query 支援多列 Rows，直到 Close／讀盡才釋放占用，Scan／Err 的延遲錯誤會使根 rollback-only。Rows.Conn 回傳 nil；沒有公開 Batch／交易控制入口。

RLS 與 schema 權限由部署／fixture 建立；此 Resource 不執行 DDL、不提升 DB role，也不以 Pool 自動提交補救 Scope 缺漏。應用 role 不得是 owner、superuser、BYPASSRLS 或任何具特權／擁有表角色的成員（涵蓋 `NOINHERIT` / `SET ROLE`）；組裝端應於啟動階段呼叫 `res.ValidateAppRole(ctx)`（或搭配 `WithOwnedSchemas` 並驗證 schema 存在、`WithForceRLSTables`）即時驗證，違規即回傳 `ErrUnsafeRole` 阻擋啟動。Bookstore schema 與 sqlc 用法見 [Infrastructure](../../examples/bookstore/infrastructure/README.md)。

驗證：依 [開發與驗證指南](../../docs/guides/development.md) 設定服務後執行 `go test -tags=integration ./tests/integration/flow`，涵蓋真實提交、取消 Begin、第二次 SQL 失敗、RLS、過期 context 與併發拒絕。

已消耗的資料庫錯誤、busy 與資源不相容即使被呼叫端捕捉仍使根回滾。清理不安全的連線以 Hijack／關閉移出 Pool；只有收到 PostgreSQL 明確回滾證據才分類 RolledBack，無法確認的 Commit 保留 Unknown。Resource 不支持非交易 RLS 操作。驗收見 [M2 指南](../../docs/guides/development.md)。

`ScopeInventory{Pool,Tables}.RequiredKinds` 是部署啟動的專用 metadata Port，descriptor 明示 Schema／Table／KindColumn，僅列出 owner Kind。普通 app 連線若受 RLS 過濾就不能證明完整性，Adapter 直接拒絕。組裝者需提供完整 metadata 可見性且限制其查詢權限，或實作受控治理函式的 Inventory；不把這條連線交給業務 Repository。任何表缺漏／讀取錯誤均阻擋 Ready。

## 交易級 advisory lock

`AdvisoryXactLock(ctx, namespace, key)` 在目前 ReadWrite UOW 內等待取得 `pg_advisory_xact_lock`；`TryAdvisoryXactLock` 不等待並回報是否取得。鎖由引擎在 COMMIT／ROLLBACK 時釋放，不需也不能手動釋放，不會殘留在連線池。UOW 外、ReadOnly UOW 或空的 namespace／key 一律拒絕。`AdvisoryXactKey` 以長度前綴 SHA-256 映射鍵值，與 `platform/lock/postgres.AdvisoryKey` 相同，因此兩者對同一（prefix, key）互斥（[ADR21](../../docs/adr/ADR21-v082-framework-gap-remediation.md)）。
