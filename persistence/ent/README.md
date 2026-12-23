# Ent 與工作單元

`github.com/pangolin-framework/pangolin/persistence/ent` 是獨立 Go 模組，測試使用 Ent v0.14.6。以 `adapter` 作為其 import 別名，`ent` 則指應用產生的 client。啟動時以與 UOW manager 相同的資料庫方言組裝。以下假設有 Item 實體和 label 欄位。

```go
drv, err := adapter.NewDriver(resource.Dialect())
if err != nil { return err }
client := ent.NewClient(ent.Driver(drv))
defer client.Close()
return manager.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(ctx context.Context) error {
    item, err := client.Item.Create().SetLabel("book").Save(ctx)
    if err != nil { return err }
    _, err = client.Item.Get(ctx, item.ID)
    return err
})
```

- 僅傳入 callback 的 context。UOW 外查詢、寫入與 `client.Tx` 都會得到 `UOW_REQUIRED`。關閉 client 不會關閉 pool。
- `client.Tx(ctx)` 要求已有交易，採 `Required` 語意。內層 Commit 不提交資料，Rollback 將根交易標記為 rollback-only。沒有 savepoint。請勿跨 UOW 或平行使用同一交易。
- 一般 Ent SELECT 走 `Query`，其餘含 RETURNING 走 `QueryWrite`，MySQL 的自增 ID 由 Exec 結果提供。僅適用可信任的 Ent SQL，複雜原生查詢應以 `database.Current` 明示讀寫意圖。遷移在部署階段另行執行。
- 內建 cursor 支援 `database.ColumnRows.Columns()`。`database.ColumnTypeRows` 為可選能力，原生 pgx 不提供 `database/sql` 欄位型別。讀完 rows 後須關閉並檢查錯誤。
- 在本目錄執行 `go test .` 驗證 SQLite。隔離測試環境另設 `PANGOLIN_M1_ADMIN_DSN` 與 `PANGOLIN_TEST_MYSQL_DSN` 後執行 `go test -tags integration -count=1 .`，測試會建立並刪除專用資料庫。

整合測試會終止自行建立的 PostgreSQL 與 MySQL 測試連線，驗證回滾與連線池復原。請僅使用隔離測試資料庫。鎖定讀取包含 `FOR NO KEY UPDATE`、`FOR KEY SHARE` 和 `LOCK IN SHARE MODE`，必須在可寫交易內執行。
