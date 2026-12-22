---
title: 功能相容性與支援邊界
sidebar_label: 相容性與邊界
description: 一覽 panGOlin v0.8.5 所有已驗證交付的能力、三資料庫中立化範圍、工具鏈版本與尚未涵蓋的明確邊界，協助團隊評估導入範圍。
---

本頁對應 **panGOlin Framework v0.8.5** 正式版本（已發布版本 `v0.8.3`、`v0.8.2`、`v0.8.1`、`v0.7.1`、`v0.6.0`、`v0.5.1`、`v0.4.0`、`v0.3.0`、`v0.2.0` 與 `v0.1.0` 完整相容矩陣保留於版本選單的 **`v0.8.3`**／**`v0.8.2`**／**`v0.8.1`**／**`v0.7.1`**／**`v0.6.0`**／**`v0.5.1`**／**`v0.4.0`**／**`v0.3.0`**／**`v0.2.0`**／**`v0.1.0`** 快照中；`v0.7.0` 已宣告 `retract` 並由 `v0.7.1` 及後續版本完整取代）。在將某項能力導入正式專案前，請先透過下表核對實際支援邊界。

---

## 1. 核心與平台能力矩陣

| 能力模組 | v0.8.5 已交付並經驗證 ✅ | 導入前務必注意的明確邊界 ⚠️ |
|---|---|---|
| **模組與生命週期** | Root Type 相依 DAG、穩定拓撲排序、三段 Configure、優雅停機 Drain、`kernel/vfs` 模組資源疊層 | 刻意不提供執行期動態熱插拔模組 |
| **依賴注入（DI）與時鐘（Clock DI）** | 建構子自動解析、`AddSingleton`／`AddTransient`／`AddOperation`、泛型 `Resolve[T]`、`rt.OpenScope`、跨模組 `Export` 與顯式 `Replace` 紀錄；`kernel/clock` 雙層介面（`Clock`／`TimerClock`／`System()`／`*Fake`／`NewSentinelFake()`）由 Runtime 內建 Singleton 自動注入 | Singleton 不可捕獲 Operation 服務；建構子必須回傳具象型別；業務程式碼與 SQL DML 禁止私自呼叫 `time.Now()`／`time.Sleep()`／`NOW()` |
| **啟動設定（Config）** | `defaults < file < environment < cli` 合併、`EnvSource` 命名風格與必填／URL 驗證 | 檔案與環境變數讀取由應用入口明確映射 |
| **工作單元（UOW）** | `application.CommandResult`／`QueryResult`、`Required`／`RequiresNew` / `Nested`、三種隔離級別、Deadline、`UOW_COMMIT_UNKNOWN` 與完成回呼 | 不提供非交易寫入、Suppress、跨資料庫原子提交或隱式重試 |
| **Entity-First 與中立資料存取** | `domain` 能力介面、泛型 `persistence/datafilter`、`EntityMeta[T]`、`DialectFromConfig`、`RowLock`（`FOR UPDATE`／`FOR SHARE`／`NOWAIT`／`SKIP LOCKED`）、PostgreSQL `AdvisoryXactLock`、`persistence/seed` 與 `persistence/database` 全面支援 **PostgreSQL、MySQL、SQLite** | 能力差異於組裝期由 `database.Admit` 誠實檢核（MySQL／SQLite 無原生 `FORCE RLS` 與交易級 Advisory Lock；SQLite 無交易級 ReadOnly 且對 `NOWAIT`／`SKIP LOCKED` 回傳 `ErrCapabilityRequired`）；CLI `pangolin new` 預設仍以 PostgreSQL 組裝 |
| **Application／HTTP** | 統一 Command／Query 政策、`application.Runner` `AuthzTiming`（預設 `AuthzTimingInUOW`，早於冪等重播）、提交後才回應 2xx、`StreamOperation` 短交易、Problem Details、可信反向代理 `ClientResolver`、安全標頭（`Default`/`Admin`）、嵌入式 `SPAHandler` 與 `VersionedRouter`（RFC 9745/8594 `Deprecation`/`Sunset`） | HTTP `Command` 拒絕加入外層 UOW；串流連線不可用單筆長交易包住 |
| **登入、金鑰與認證模組** | 協定中立 `identity.Verifier`／`Pipeline`、RS256 JWKS、`security/authn.KeyRingJWT`（`HS256`/`EdDSA`/`ES256`/`RS256`）、`security/keyring`（三庫 UOW 感知自動初始化與 AES-256-GCM 信封加密）、`modules/identity`（Argon2id、選填 Email、動態 TTL／閒置逾時、Session／Refresh 防重放、審核佇列、TOTP、Impersonation、`CheckAccountActive`、UOW 對齊）、獨立子模組 `modules/identity/oidc`（企業私網／自簽 CA TLS、群組白名單、外接 `StateStore`、信任世代／設定 Revision／Provider Incarnation／實例級 `LinkID` 圍欄、`Config.LinkTx` 與嚴格 `ValidateSubject`）、`modules/apikey`（標準 Base62、`IndependentService`/`CreatorBound` 雙模式、`NewAuthorizer`、`Revalidate`、`Store.GetForShare`、`ListPage`/`ListByCreatorPage` 分頁、撤銷原因、UOW 對齊），以及 **`modules/pubkeyauth`**（RFC 10027 公鑰帶外認證、手動匯入、指紋驗證單次 Challenge、撤銷元資料與 UOW 對齊；舊版 `modules/deviceauth` 已於 v0.6.0 作廢） | Cookie 寫入須自備 CSRF 保護；`modules/identity/oidc` 為獨立 Go sub-module；`modules/pubkeyauth` 非 OAuth 2.0 Device Flow（RFC 8628）；`modules/apikey` 須明示 `DefaultMode`；尚未內建 OAuth 2.1 Authorization Server |
| **多租戶、單租戶與授權** | 即時資格 Authority（`tenancy/database` 支援 **PostgreSQL／MySQL／SQLite**）、單租戶 Preset（`tenancy.NewSingleTenant`）、新根 UOW revision 重驗、`scope.MembershipChecker`、預設拒絕 + 跨四層統一父權限顯式拒絕、ABP 式 `policy.Registry`、三庫 `security/policy/database`（含多來源 `Origin`／`SyncOriginRoles`、角色反查／級聯刪除、全方法 UOW 外短交易 PostgreSQL `FORCE RLS`）、`postgres.ValidateAppRole` 啟動角色檢查與 `archguard` 未定義權限碼靜態掃描 | 權威故障預設拒絕；絕不信任請求 DTO 自報 Tenant／Scope；MySQL／SQLite 無引擎級 RLS，由應用層 Owner 過濾與 `database.Admit` 把關 |
| **組織治理（可選）** | `modules/organization`（透過 `AuthorityDB` + `Dialect` + `MigrationsFor` 支援 **PostgreSQL／MySQL／SQLite**，三庫均具 DB Trigger 同步撤權轉入永久 `ownerless`，並保留 `AuthorityPool` PG 相容路徑、HTTP Handler、Ownerless 復原、Bundle v1 Provider 替換） | 父層無子層資料聯集；已有非 Tenant 資料時不可直接降回 `tenant-only`；開啟 `log_bin=ON` 之 MySQL 8.4 套用 `4800017` 觸發器需 `SUPER` 或 `log_bin_trust_function_creators = 1` |
| **稽核與冪等** | `platform/audit`（`NewRecorder`、SHA-256 Hash-Chain `v2`/`v3`、可插拔 `WithEntryHasher`/`WithGenesisHash`/`WithLegacyVerifyHashers`、`domain.ExtraProperties` + 敏感鍵防護、`WithEnricher`、`WithWriteHook`、跨三庫 B-Tree 索引表 `record_attributes`、`Actions[]`/`Attributes`/Keyset `Cursor`、`ExportWithCursor`、`WithCSVExtraColumns`、`VerifyChain`、`PreviewArchiveBefore`、驗證後刪除歸檔 `ArchiveBefore`、離線 `VerifyArchiveChain`、自我稽核去重、`platform/audit/http` 自訂選項）與 `persistence/idempotency` 全面支援 **PostgreSQL／MySQL／SQLite** | 結果保護器（加密／編碼）與保留視窗須由部署明確配置；SQLite 寫入端須使用 `_txlock=immediate` 保序；`record_attributes` 僅索引顯式宣告於 `WithIndexedProperties` 之頂層純量鍵 |
| **資料庫遷移** | `migration.New(db, dialect, ..., opts...)` 搭配 Goose 全面支援 **PostgreSQL（Advisory Lock）、MySQL（`GET_LOCK`）與 SQLite**，預設啟用受 SHA-256 雜湊保護之 `WithAllowOutOfOrder(true)` 跨命名空間補跑與 `CheckModulesCompatibility` 模組完整集合檢查，含 29 項全平台持久化模組 `MigrationsFor(engine)`（含 `4910001`–`4930001`） | 部署與 API 必須分開最小權限角色；API 啟動絕不自動執行 DDL |
| **事件與即時通訊** | 版本化 Registry、Local FIFO Bus、中立 `events/database`（**PostgreSQL／MySQL／SQLite** Outbox／Inbox）與 `events/postgres`（含 PG GUC 許可槽背壓）、租約 fencing、NATS JetStream、可選 SignalR 即時通訊 | At-least-once 配送，外部副作用需穩定冪等鍵；`--realtime` 專案須另跑 Outbox Worker；PG 級 Trigger 容量許可槽僅限 `events/postgres`；其他 Broker Adapter 尚未提供 |
| **持久化背景工作與排程** | 中立 `platform/jobs/database`（**PostgreSQL／MySQL／SQLite**）與 `platform/jobs/postgres`；單次／延後 Job、純標準庫 5 欄位 Cron 排程（時區／DST／Misfire／Per-Tenant 隔離／選主防重）、版本 Registry、租約、取消、有界重試、同交易 Audit 重送 | At-least-once 執行（Handler 需冪等）；Cron 刻意不支援秒級 6 欄位與非標準方言 |
| **觀測與維運** | 明確注入 OpenTelemetry、遮罩 JSON Logs、`/livez`／`/readyz`、資料庫級有界背壓與 `QUEUE_PRESSURE` 告警、`tools/archguard` 靜態架構護欄（含 `PERMISSION_UNDEFINED`、`I18N_KEY_MISSING` 與 5 條時鐘反繞過規則） | Exporter／Sampling／Retention 由應用設定；Metrics 禁止放無界 Tenant／Org Labels |
| **設定、Editions、快取與分散式鎖** | 5–7 層 Settings（三庫加密／鎖定／鏈解析／跨節點重載）、`platform/features` Editions／Plans 與管理端 HTTP API、`platform/cache`（`Typed[T]`、`HostResource`、`GetMany`/`SetMany`、`EphemeralStore`）、獨立子模組 `platform/cache/redis`（Lua 原子腳本 + Cluster Hash-Tag）、`platform/lock`（Memory／PostgreSQL Advisory Lock／Redis Lua + Fencing Token） | `Memory` 僅限單程序；跨實例請注入 `platform/cache/redis` 或 `platform/lock/postgres` |
| **限流、i18n、Blob、Webhooks 與分享碼** | `platform/ratelimit`（4 種演算法 + 租戶時區日曆窗 + 三維度登入防爆破預扣，Memory 與 Redis Lua 雙後端）、`platform/i18n`（VFS JSON 合併 + 三庫 DB 覆寫 + 租戶時區）、`platform/blob`（Local + 獨立子模組 `platform/blob/s3` + 三庫硬配額帳本／硬上傳租約／晚到寫入圍欄墓碑與 `FinalizeOrphan` GC）、`modules/webhook`（三庫單交易 `FinalizeDelivery` + SSRF 防護 + 雙密鑰輪替）與 `modules/sharelink`（三庫雜湊分享碼） | 多節點限流建議啟用 NTP 時鐘同步；`platform/blob/s3` 與 `platform/cache/redis` 為獨立 Go sub-module；`blob.Container.Stage`/`Overwrite`/`CollectOrphans` 禁止於活躍 UOW 內呼叫 |
| **狀態機、發號機、標籤與物件版本** | `platform/statemachine`（+ 三庫歷史 `4800001`）、`platform/sequence`（三庫原子計數 `4800002`／`4800009` + `CodeGenerator`）、`modules/serialnumber`（混合進位里程表 + 多層 `OverflowTiers` + HTTP）、`modules/objecttags`（三庫 `4800003` + HTTP + 獨立 `modules/objecttags/sharelink` 橋接）、`modules/objectversioning`（三庫 `4800004`／`4800010` + 正規化去重 + Diff/Reconcile + 獨立 `modules/objectversioning/blob` 橋接） | 跨選用模組整合一律透過獨立橋接包完成（由 `archguard` `MODULE_BRIDGE_ISOLATION` 把關）；`ObjectVersioning` 僅於明確 `Commit`/`Publish`/`Restore` 產版 |
| **工作流、Saga 與多服務演進** | `modules/workflow`（三庫 `4800005`／`4800011` DB-backed 引擎）、`modules/processmanager`（三庫 `4800006`／`4800012` 事件驅動 Saga + `timeout_token`）、`transport/http/propagation`（`X-Pangolin-Context` 簽章傳播，預設 fail-closed）、`platform/definitions`（三庫 `4800007`／`4800013` 服務命名空間定義）、`persistence/tenantdb`（三庫 `4800008`／`4800014` 信封加密混合路由 + `PoolCache` + 去重遷移）與 `domain.ExtraProperties` | 外部重型工作流引擎（如 Temporal）保留中立契約供獨立 sub-module 橋接；`tenantdb` 不承諾跨實體資料庫的單筆原子提交 |
| **panGOlin CLI** | `new`（`tenant-only`／`organization`／`--realtime`）、`module add --preset service`、`migrate`、`seed`、`doctor --live`、`generate openapi`、`upgrade` | `--preset crud` 明示不支援；多版本 OpenAPI 由實際註冊路由的 `VersionedRouter.OpenAPIHandler`／`WriteOpenAPIFiles` 輸出；生成專案內附同版 `framework/` 受管 bundle（供 `pangolin upgrade` 驗證與升級） |

---

## 2. 實測驗證的工具鏈與外部相依版本

- **Go**：`1.27.4`
- **完整三資料庫平台整合驗證環境**：PostgreSQL `18.7`、MySQL `8.4`、內嵌純 Go SQLite（`modernc.org/sqlite`，不需 CGO 或外部資料庫程序），另含 NATS `2.15.3`（JetStream FileStorage）
- **基礎教學需求**：零外部服務，僅需 Go（執行倉庫完整範例時另需 Git）。

> **兩種 Bookstore 提醒**：CLI 生成的專案（HTTP 200、`id`/`title`）與框架內 `examples/bookstore`（HTTP 201、`id`/`title`/`version`）為兩套獨立示範，詳見[生成教學](../tutorials/generated-bookstore.md)與[Bookstore API 參考](bookstore-api.md)。
