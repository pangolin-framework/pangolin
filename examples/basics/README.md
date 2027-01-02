# 套件使用範例

這是一個獨立 Go module，透過 require／本機 replace 引用 Framework，展示應用開發者如何使用公開 API。下表的核心範例不需要外部資料庫、Broker、Python 或 Node。

從本目錄執行：

| 命令 | 學習目標 |
|---|---|
| `go run ./checkout` | [書店結帳](checkout/README.md)以兩個模組和 DI 組裝 HTTP API，透過記憶體 SQLite 串起六個領域概念，驗證成功、重複確認與收據失敗回滾 |
| `go run ./hello` | 建立並執行第一個 Root 裝配模組（`kernel/app.Run`） |
| `go run ./root-greeting` | Root 裝配：建構子註冊、模組預設與環境覆寫 |
| `go run ./greeting-app` | 進階相容：明示 `module.Module` 清單與 `Host.Start` |
| `go run ./configuration` | 預設設定與環境覆寫 |
| `go run ./dependency-injection` | 進階相容：獨立 `kernel/di` Registry／Container |
| `go run ./root-lifecycle` | Root 裝配：Type 參照相依、依序啟動與反序停機 |
| `go run ./lifecycle` | 進階相容：明示清單的多模組啟停與 `host.Ready` |
| `go run ./event-envelope` | 建立、編碼與讀回 Integration Event |
| `go run ./authorization` | Tenant／Scope 授權、User deny 優先與 Feature 不授權 |
| `go run ./scoped-policy` | 多層 Scope 階層（`tenant` → `org.enterprise` → `org.organization`、`GovernanceOnly`）搭配 `GrantAuthorizer`、雙權限 `ResourcePolicy` 與 User Deny 覆寫角色 Allow（無需 Docker） |
| `go run ./external-authz` | Mode C 外部權威（`security/scope/external`）搭配 `RoleTemplateStore` 與 `*policy.GrantAuthorizer` |
| `go run ./outbox-inbox` | 現代 Outbox／Inbox 可靠事件配送（`events/database.NewBoundedStore`、`outbox.Worker`、`inbox.Receiver` 去重與內容衝突、`inbox.Worker` 同交易投影與 `application.Runner`，無需 Docker） |
| `go run ./startup-checks` | 啟動期 `app.StartupChecks` 與 `migration.New(...).CheckCompatibility` 在 `Start` 前攔截未遷移資料庫 |
| `go run ./commit-unknown` | `UOW_COMMIT_UNKNOWN` 故障模擬、`transport/http.WriteError` HTTP 503 Problem Details 與 `idempotency.Store.Query` 對帳（`succeeded` / `unknown`） |
| `go run ./paging-dto` | 統一分頁契約（`application/paging`）、`EntityMeta` keyset SQL、`DecodeQuery` 與 OpenAPI 3.1 自動 DTO Schema |
| `go run ./platform-services` | Settings／Features／Cache 分層設定、quota 上限與租戶隔離快取 |

完整教學位於 [官方文件來源](../../docs/site/content/intro.md)，網站建置時從這些原始碼生成展示片段，不手動維護另一份程式副本；正式文件快照保存對應的程式碼。各範例的 README 說明執行、設定與預期輸出。`python scripts/docs_examples.py` 從 repository root 在獨立使用者專案執行所有範例，驗證文件中的完整操作。

`jetstream` 是 Bookstore 教學環境的明確初始化工具，需要真實 NATS；不屬於上述無外部服務的入門範例。

`transactions` 是使用真實 PostgreSQL 的 [交易傳播教學](transactions/README.md)，需先準備 Bookstore 資料庫與 PANGOLIN_DSN。以 `python scripts/docs_examples.py --database` 在獨立 consumer 專案實際執行；一般命令則仍編譯該程式與組織組裝指南，不假報資料庫操作成功。

`observability` 是不需外部服務的完整 OpenTelemetry／JSON log／Health 範例，執行方式與邊界見 [README](observability/README.md)。
