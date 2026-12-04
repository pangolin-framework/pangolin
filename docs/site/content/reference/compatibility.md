---
title: 功能相容性與支援邊界
description: 一覽 panGOlin v0.4.0-dev 開發軌道所有已驗證交付的能力、三資料庫中立化範圍、工具鏈版本與尚未涵蓋的明確邊界，協助團隊評估導入範圍。
---

本頁對應 **panGOlin Framework v0.4.0-dev** 開發軌道（已發布版本 `v0.3.0`、`v0.2.0` 與 `v0.1.0` 完整相容矩陣保留於版本選單的 **`v0.3.0`**／**`v0.2.0`**／**`v0.1.0`** 快照中）。在將某項能力導入正式專案前，請先透過下表核對實際支援邊界。

---

## 1. 核心與平台能力矩陣

| 能力模組 | v0.4.0-dev（承襲 v0.3.0）已交付並經驗證 ✅ | 導入前務必注意的明確邊界 ⚠️ |
|---|---|---|
| **模組與生命週期** | Root Type 相依 DAG、穩定拓撲排序、三段 Configure、優雅停機 Drain、`kernel/vfs` 模組資源疊層 | 刻意不提供執行期動態熱插拔模組 |
| **依賴注入（DI）** | 建構子自動解析、`AddSingleton`／`AddTransient`／`AddOperation`、泛型 `Resolve[T]`、`rt.OpenScope`、跨模組 `Export` 與顯式 `Replace` 紀錄 | Singleton 不可捕獲 Operation 服務；建構子必須回傳具象型別 |
| **啟動設定（Config）** | `defaults < file < environment < cli` 合併、`EnvSource` 命名風格與必填／URL 驗證 | 檔案與環境變數讀取由應用入口明確映射 |
| **工作單元（UOW）** | `application.CommandResult`／`QueryResult`、`Required`／`RequiresNew`、三種隔離級別、Deadline、`UOW_COMMIT_UNKNOWN` 與完成回呼 | 不提供非交易寫入、Savepoint、Suppress、跨資料庫原子提交或隱式重試 |
| **Entity-First 與中立資料存取** | `domain` 能力介面、泛型 `persistence/datafilter`、`EntityMeta[T]`、`DialectFromConfig`、`persistence/seed` 與 `persistence/database` 全面支援 **PostgreSQL、MySQL、SQLite** | 能力差異於組裝期由 `database.Admit` 誠實檢核（MySQL／SQLite 無原生 `FORCE RLS`，SQLite 無交易級 ReadOnly）；CLI 範例專案 `pangolin new` 預設仍以 PostgreSQL 組裝 |
| **Application／HTTP** | 統一 Command／Query 政策、提交後才回應 2xx、`StreamOperation` 短交易、Problem Details、可信反向代理 `ClientResolver`、安全標頭（`Default`/`Admin`）、嵌入式 `SPAHandler` 與 `VersionedRouter`（RFC 9745/8594 `Deprecation`/`Sunset`） | HTTP `Command` 拒絕加入外層 UOW；串流連線不可用單筆長交易包住 |
| **登入、金鑰與認證模組** | 協定中立 `identity.Verifier`／`Pipeline`、RS256 JWKS、`security/authn.KeyRingJWT`（`HS256`/`EdDSA`/`ES256`/`RS256`）、`security/keyring`（三庫自動初始化與 AES-256-GCM 信封加密）、`modules/identity`（Argon2id、Session、Refresh 輪替防重放、審核佇列、TOTP、Impersonation）、獨立子模組 `modules/identity/oidc`、`modules/apikey` 與 `modules/deviceauth`（Ed25519 + HTTP 請求簽章） | Cookie 寫入須自備 CSRF 保護；`modules/identity/oidc` 為獨立 Go sub-module；裝置登入 CLI QR code 應隔離於客戶端工具 |
| **多租戶、單租戶與授權** | 即時資格 Authority（`tenancy/database` 支援 **PostgreSQL／MySQL／SQLite**）、單租戶 Preset（`tenancy.NewSingleTenant`）、新根 UOW revision 重驗、預設拒絕 + User Deny 優先、ABP 式 `policy.Registry`、三庫 `security/policy/database` 自訂角色與多 Provider Grant、`security/policy/http` 與 `archguard` 未定義權限碼靜態掃描 | 權威故障預設拒絕；絕不信任請求 DTO 自報 Tenant／Scope；MySQL／SQLite 無引擎級 RLS，由應用層 Owner 過濾與 `database.Admit` 把關 |
| **組織治理（可選）** | `modules/organization`（透過 `AuthorityDB` + `Dialect` + `MigrationsFor` 支援 **PostgreSQL／MySQL／SQLite**，並保留 `AuthorityPool` PG 相容路徑、HTTP Handler、Ownerless 復原、Bundle v1 Provider 替換） | 父層無子層資料聯集；已有非 Tenant 資料時不可直接降回 `tenant-only`；PG 另有 DB Trigger 同步撤權，MySQL／SQLite 需於應用層同步 |
| **稽核與冪等** | `platform/audit`（`NewRecorder`）與 `persistence/idempotency`（`Config.Dialect`）全面支援 **PostgreSQL／MySQL／SQLite**；同交易必要 Audit、獨立安全拒絕日誌、DB 唯一鍵冪等保留／重播與 `Unknown` 對帳 | 結果保護器（加密／編碼）與保留視窗須由部署明確配置 |
| **資料庫遷移** | `migration.New(db, dialect, ...)` 搭配 Goose 全面支援 **PostgreSQL（Advisory Lock）、MySQL（`GET_LOCK`）與 SQLite**，含各套件 `MigrationsFor(engine)` 與 API 啟動唯讀相容性檢查 | 部署與 API 必須分開最小權限角色；API 啟動絕不自動執行 DDL |
| **事件與即時通訊** | 版本化 Registry、Local FIFO Bus、中立 `events/database`（**PostgreSQL／MySQL／SQLite** Outbox／Inbox）與 `events/postgres`（含 PG GUC 許可槽背壓）、租約 fencing、NATS JetStream、可選 SignalR 即時通訊 | At-least-once 配送，外部副作用需穩定冪等鍵；`--realtime` 專案須另跑 Outbox Worker；PG 級 Trigger 容量許可槽僅限 `events/postgres`；其他 Broker Adapter 尚未提供 |
| **持久化背景工作** | 中立 `platform/jobs/database`（**PostgreSQL／MySQL／SQLite**）與 `platform/jobs/postgres`（含 PG GUC 許可槽）；單次／延後 Job、版本 Registry、租約、取消、有界重試、同交易 Audit 重送 | At-least-once 執行（Handler 需冪等）；複雜 Cron 排程尚未提供 |
| **觀測與維運** | 明確注入 OpenTelemetry、遮罩 JSON Logs、`/livez`／`/readyz`、資料庫級有界背壓與 `QUEUE_PRESSURE` 告警、`tools/archguard` 靜態架構護欄 | Exporter／Sampling／Retention 由應用設定；Metrics 禁止放無界 Tenant／Org Labels |
| **設定、Features 與快取** | 5–7 層 Settings（含 JSON 陣列鍵）、三庫 `platform/settings/database`、AES-256-GCM 加密設定、組態鎖定（`Locked`）、來源解析鏈（`Chain`）、清單刪除前保護 Hook、跨節點重載與 `platform/settings/http`；Boolean／Quota／Enum + Ceiling；Scoped Memory Cache | `Memory Cache` 僅存在單一程序；Redis Adapter 規劃於 v0.4.0 |
| **panGOlin CLI** | `new`（`tenant-only`／`organization`／`--realtime`）、`module add --preset service`、`migrate`、`seed`、`doctor --live`、`generate openapi`、`upgrade` | `--preset crud` 明示不支援；多版本 OpenAPI 由實際註冊路由的 `VersionedRouter.OpenAPIHandler`／`WriteOpenAPIFiles` 輸出；生成專案內附同版 `framework/` 受管 bundle（供 `pangolin upgrade` 驗證與升級） |

---

## 2. 實測驗證的工具鏈與外部相依版本

- **Go**：`1.27.4`
- **完整三資料庫平台整合驗證環境**：PostgreSQL `18.7`、MySQL `8.4`、內嵌純 Go SQLite（`modernc.org/sqlite`，不需 CGO 或外部資料庫程序），另含 NATS `2.15.3`（JetStream FileStorage）
- **基礎教學需求**：零外部服務，僅需 Go（執行倉庫完整範例時另需 Git）。

> **兩種 Bookstore 提醒**：CLI 生成的專案（HTTP 200、`id`/`title`）與框架內 `examples/bookstore`（HTTP 201、`id`/`title`/`version`）為兩套獨立示範，詳見[生成教學](../tutorials/generated-bookstore.md)與[Bookstore API 參考](bookstore-api.md)。
