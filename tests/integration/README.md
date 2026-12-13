# 跨套件真實服務整合測試（`tests/integration`）

本目錄收斂所有需要真實資料庫（PostgreSQL 18.7 / MySQL 8.4 / SQLite）、NATS JetStream 2.15.3 或測試 IdP 的跨套件整合測試（皆標註 `//go:build integration`），以單一整合套件群組執行，不再依早期里程碑拆分成獨立步驟。

| 套件 | 驗證範圍 |
|---|---|
| `tests/integration/flow` | 端到端交易提交／回滾、Tenant RLS 與 Outbox 基礎路徑 |
| `tests/integration/uow` | UOW `Required`／`RequiresNew`、唯讀子視圖、Deadline、Commit Unknown 代理與串流短範圍 |
| `tests/integration/isolation` | 多租戶／Resource Scope／Organization 治理、RLS、FK、事件 Outbox／Inbox、冪等與前向遷移 |
| `tests/integration/resilience` | 持久化背景工作、容量 Permit 完整性、Broker 斷線復原、10,000 筆負載、優雅停機與 OpenTelemetry 關聯 |
| `tests/integration/cli` | `pangolin migrate status` 與真實資料庫遷移狀態查詢 |
| `tests/integration/drills` | 五項可執行發布演練（乾淨重建、前向升級、備份還原、負載基線、安全審查） |
| `tests/integration/realtime` | SignalR 即時通訊雙節點、Broker 生命週期、Commit Unknown 對帳與關閉即時模組回歸 |

跨引擎資料存取與三資料庫可攜性測試分別位於 [tests/database](../database/README.md) 與 `tests/portability`；完整服務啟動與執行方式見 [開發與驗證指南](../../docs/guides/development.md)。
