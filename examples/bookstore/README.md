# Bookstore：M1 真實垂直範例

> **重要提醒（給新專案與 AI Agent）**：本目錄保留 **M1 垂直切片的 E2E 回歸測試夾具**，包含舊版 `[]module.Module` / `di.NewKey` 組裝（[bootstrap/run.go](bootstrap/run.go)）與直接呼叫 `r.Pool.Begin` 的 M1 手刻 `Replicator`（[infrastructure/replication.go](infrastructure/replication.go)）。為維持既有 API 契約與整合測試相容性，本目錄程式碼維持原樣。
>
> **開發新功能或讓 AI 參照現代寫法時，請勿照抄 `infrastructure/replication.go` 的 `Pool.Begin` 或 `bootstrap/run.go` 的舊式 `[]module.Module`**，請改依下列順序參照：
> 1. `pangolin new` 生成專案（`foundation` + `modules/books` + `pangolin module add --preset crud|scope`）
> 2. [examples/basics/checkout](../basics/checkout/README.md)（現代 Root DI + `database.EntityMeta` + Local Event + 回滾）
> 3. [examples/moduleapp](../moduleapp/README.md)（跨模組 Contracts `Export` / `DependsOn` 與私有服務可見性）
> 4. [examples/basics/outbox-inbox](../basics/outbox-inbox/README.md)（現代 `events/database.NewBoundedStore` + `outbox.NewPublisher`/`Worker` + `inbox.NewReceiver`/`Worker` + `application.Runner`）

此範例展示 HTTP → Application → Required Tx → PostgreSQL／Outbox，再由獨立 Worker 經 JetStream → Inbox → Read Model。純 tenant-only，不建立假 Organization；完整組織範本由 M5 交付。

套件使用者可從[Bookstore 教學](../../docs/site/content/tutorials/bookstore.md)開始；[demo.ps1](scripts/README.md) 提供自己的本機服務初始化／停止，不需要呼叫內部測試 harness。

| 目錄 | 責任與說明 |
|---|---|
| [domain](domain/README.md) | Book 不變條件、Repository Port，無外部 Adapter import |
| [application](application/README.md) | Create／Get 編排與 UOW／事件 Port |
| [infrastructure](infrastructure/README.md) | pgx/sqlc Repository、RLS schema、Outbox／Inbox／Projection 薄片 |
| [bootstrap](bootstrap/README.md) | DI／Module／Config／HTTP 與 Worker 的程序組裝 |
| [HTTP Adapter](transport/http/README.md) | 路由、JWT／Scope、Problem Details 與提交後回應 |
| [API 入口](cmd/api/README.md)、[Worker 入口](cmd/worker/README.md) | 各自獨立的程序與退出／停機方式 |
| [internal/testkit](internal/testkit/README.md) | 只供範例 E2E 使用的 crash／對帳程序 |

可執行入口為 `go run ./examples/bookstore/cmd/api`、`go run ./examples/bookstore/cmd/worker`；完整環境、連線變數、固定工具、測試與停機步驟見 [M1 開發指南](../../docs/guides/development.md)。

此範例只有 M1 所需薄流程，不代表完整 UOW、安全、通用事件 Adapter、CLI、冪等或 Organization 已交付。每個子模組的 README 列出其邊界及測試。
