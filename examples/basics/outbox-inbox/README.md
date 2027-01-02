# 現代 Outbox／Inbox 可靠事件配送（無需 Docker）

本例使用現代框架公開 API（`events/database.NewBoundedStore`、`events/outbox`、`events/inbox`、`application.Runner`、`persistence/database.EntityMeta` 與 SQLite）完整示範：

1. 在單一寫入 UOW 內同時寫入 `books` 與暫存 Outbox Integration Event（`PublishJSON`）。
2. 由 `outbox.Worker` 在交易外透過租約 fencing 配送至模擬 Broker。
3. 由 `inbox.Receiver` 驗證來源、寫入持久化去重表，並偵測同 `event_id` 不同內容的衝突告警（`inbox.ErrContentConflict`）。
4. 由 `inbox.Worker` 以 `service` 身分重綁 Scope，在同一寫入交易內持有行鎖完成 `book_views` 投影並標記 `processed`。

> 本範例示範的是取代 `examples/bookstore/infrastructure/replication.go`（M1 手刻 `r.Pool.Begin`）的現代寫法。

前置條件是倉庫指定版本的 Go，以及本機 Framework checkout。從倉庫根目錄執行：

```powershell
Set-Location examples/basics
go run ./outbox-inbox
```

預期輸出：

```text
outbox_dispatched=true
inbox_duplicate_deduped=true
inbox_content_conflict=true
inbox_projected=true views=1
```

完整程式位於 [main.go](main.go)。驗證方式：從倉庫根目錄執行 `python scripts/docs_examples.py`。
