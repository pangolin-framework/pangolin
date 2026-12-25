---
title: panGOlin 使用指南
slug: /
description: 為 Go 工程師設計的模組化應用框架入門導覽：建立心智模型、理解邊界設計，並一步步將 panGOlin 導入你的專案。
---

**panGOlin** 是一個為中大型 **Go 應用程式**設計的模組化應用框架。它協助團隊先以「**模組化單體（Modular Monolith）**」穩健交付，同時用明確的介面契約、交易邊界、多租戶隔離與可靠事件，保留未來按模組拆分服務的彈性。

如果你已經會寫基本的 Go（struct、interface、`context.Context`、`error` 處理），但不想讓專案隨著功能增加變成一團全域變數、到處傳 `*sql.Tx` 與混亂 import 的大泥球，這份手冊就是為你寫的。

---

## panGOlin 幫你解決什麼問題？

在沒有框架約束的 Go 專案裡，隨著團隊人數與業務增加，往往會遇到幾個共同痛點。panGOlin 用清楚、可驗證的機制逐一對症下藥：

| 專案成長後的痛點 | panGOlin 的解法 | 從哪裡開始學 |
|---|---|---|
| `main.go` 越來越大、模組互相亂 import、啟動與停機順序一團亂 | **Module DAG 與生命週期**：編譯期宣告模組相依，自動拓撲排序啟動、反序優雅停機 | [建立第一個應用](getting-started/quickstart.mdx) → [功能模組](fundamentals/modules.md) |
| 服務彼此直接 `New` 造成難以測試，或全域變數暗藏狀態污染 | **建構子 DI 與可見性邊界**：未 Export 的服務對他模組不可見，支援 Singleton／Transient／Operation 存活期 | [依賴注入](fundamentals/dependency-injection.mdx) |
| 本機、測試、正式環境設定散落各處，啟動後才發現少設環境變數 | **分層組態與啟動驗證**：`預設 < 檔案 < 環境 < CLI`，缺必要設定於啟動前立即失敗 | [應用設定](fundamentals/configuration.mdx) |
| 跨服務呼叫被迫層層傳遞 `*sql.Tx`、子服務出錯被吞掉導致半套資料提交 | **工作單元（UOW）與高階 Façade**：以 `application.CommandResult`／`Within` 獨占交易生命週期，支援 `Required`／`RequiresNew` | [使用交易與工作單元](data/unit-of-work.md) |
| 業務邏輯綁死特定資料庫驅動，換資料庫或寫測試成本極高 | **中立資料存取 Port**：統一透過 `persistence/database`，可選 PostgreSQL／MySQL／SQLite Adapter | [中立資料存取與資料庫選擇](data/database.md) |
| 多租戶 SaaS 容易漏寫 `WHERE tenant_id = ?`，或被請求 Header 偽造身分 | **可信 Context + 權限 + RLS 雙重防線**：憑證驗證、Tenant／Scope 解析、明確拒絕優先與資料庫 RLS | [可擴充登入](security/authentication.md) → [多租戶](security/multi-tenancy.md) |
| 寫完資料庫再直接發訊息，發生「DB 回滾但事件已送出」的資料分裂 | **Local Event + Outbox／Inbox**：事件與業務寫入同交易保存，由背景 Worker 可靠配送並去重 | [事件格式](events/integration-events.mdx) → [可靠配送](events/reliable-delivery.md) |
| 依客戶／組織／使用者動態調整偏好、配額或快取，卻不小心跨租戶污染 | **分層 Settings、Features 與 Scoped Cache**：5–7 層繼承解析、Feature 絕不越權、快取鍵自動帶完整 Scope | [分層設定與 Features](platform/settings.mdx) → [快取](platform/cache.md) |
| 每次開新專案都要手動複製上百行啟動組裝與設定檔 | **pangolin CLI**：一鍵生成具登入、資料庫與租戶隔離的獨立專案，並支援模組骨架與診斷 | [用 CLI 建立自己的 Bookstore](tutorials/generated-bookstore.md) |

---

## 新進人員導入的建議學習路線

建議依照下面 5 個階段循序推進，**第 1–3 步只需要 Go 與 Git，不需要 Docker 或資料庫**：

```text
[階段 1：免外部服務起步（約 20 分鐘）]
  1. 安裝與建立專案 ──▶ 2. 第一個應用 (hello) ──▶ 3. 認識框架架構總覽
          │
          ▼
[階段 2：掌握核心組裝（約 30 分鐘）]
  4. 可設定的問候服務 ──▶ 5. 功能模組與依賴注入（含多模組 Contract 範例）
          │
          ▼
[階段 3：跑通完整資料庫與安全流程（需 Docker）]
  6. Bookstore 完整 API ──▶ 7. 交易傳播實作 (Required vs RequiresNew)
          │
          ▼
[階段 4：導入自己的真實專案]
  8. 用 CLI 生成獨立專案 ──▶ 9. 依需求深入資料存取、多租戶、可靠事件與背景工作
```

1. **[安裝與建立專案](getting-started/installation.md)**：建立獨立的 `hello-pangolin` Go 專案並安裝 `panGOlin v0.10.0` 套件。
2. **[第一個應用](getting-started/quickstart.mdx)**：寫出第一個模組並透過 `app.Run` 啟動與優雅停機。
3. **[安排你的應用程式（架構總覽）](concepts/architecture.md)**：先建立全站共用的心智地圖——看懂分層職責、啟動生命週期與單一請求管線。從 v0.9.0 起，也可從[實體](domain/entity.md)與[值物件](domain/value-objects.md)開始，再看[聚合根](domain/aggregate-root.md)如何維護規則、[領域服務](domain/domain-service.md)如何計算折扣、[儲存庫](domain/repository.md)如何保存訂單，以及[領域事件](domain/domain-event.md)如何傳遞結果。最後用[書店結帳實戰](domain/checkout.mdx)把六個概念串成 HTTP API。
4. **[建立可設定的問候服務](tutorials/greeting-application.mdx)**：動手結合 DI 建構子註冊、設定預設值與環境變數覆寫。
5. **[Bookstore 教學](tutorials/bookstore.md)**：啟動真實 PostgreSQL、NATS 與示範登入服務，實際體驗交易、跨租戶 403 攔截與背景事件投影。
6. **[用 CLI 建立自己的 Bookstore](tutorials/generated-bookstore.md)**：改用 `pangolin` CLI 生成可直接開發的獨立專案骨架。

> **兩種 Bookstore 範例的小提醒**：閱讀教學時請留意區分——
> - **套件內既有範例**（`examples/bookstore`，見 [Bookstore 教學](tutorials/bookstore.md)）：建立書籍回傳 **HTTP 201**，回應 JSON 含 `version` 欄位，並搭配獨立事件 Worker。
> - **CLI 生成的獨立專案**（見 [用 CLI 建立自己的 Bookstore](tutorials/generated-bookstore.md)）：建立與讀取都回傳 **HTTP 200**，回應欄位精簡為 `id` 與 `title`，方便作為新專案的乾淨起點。

已經熟悉基礎、只想直接跑某個功能的範例程式？直接前往 **[套件使用範例總覽](samples/index.md)**。

---

## 本版本（v0.10.0）支援現況

本文件對應 **panGOlin Framework v0.10.0** 正式版本（已發布版本 `v0.9.2`、`v0.9.1`、`v0.8.5`、`v0.8.3`、`v0.8.2`、`v0.8.1`、`v0.7.1`、`v0.6.0`、`v0.5.1`、`v0.4.0`、`v0.3.0`、`v0.2.0` 與 `v0.1.0` 完整文件保留於上方版本選單的 **`v0.9.2`**／**`v0.9.1`**／**`v0.8.5`**／**`v0.8.3`**／**`v0.8.2`**／**`v0.8.1`**／**`v0.7.1`**／**`v0.6.0`**／**`v0.5.1`**／**`v0.4.0`**／**`v0.3.0`**／**`v0.2.0`**／**`v0.1.0`** 歷史快照中；`v0.7.0` 與 `v0.9.0` 已宣告 `retract`，分別由 `v0.7.1` 與 `v0.9.1` 及後續版本完整取代）。

- **v0.1.0 基座功能**：Root 模組裝配與建構子 DI、組態分層與優雅停機、UOW（`Required`／`RequiresNew`）與高階 `CommandResult`／`QueryResult`、PostgreSQL／MySQL／SQLite 中立資料存取、可擴充身分驗證與多租戶／可選組織治理、Local Event 與 Outbox／Inbox 可靠配送、持久化背景工作（Jobs）與容量背壓、OpenTelemetry 觀測與健康檢查、分層 Settings／Features／Scoped Cache、可選 SignalR 即時通訊，以及 `pangolin` CLI。
- **v0.2.0 新增能力**：[模組資源疊層（`kernel/vfs`）](fundamentals/vfs.md)、[`kernel/config` 環境變數命名風格（`EnvSource`）](fundamentals/configuration.mdx)、[Entity-First 與設定驅動跨資料庫設計](data/entity-first.md)、[型別安全 DataFilter 與查詢建構](data/data-filtering-and-queries.md)、[可選 `persistence/bob` Adapter](data/bob-adapter.md)、[資料種子（`persistence/seed`）與 `pangolin seed`](data/seeding.md)、[架構護欄（`tools/archguard`）與反模式指南](reference/archguard-and-anti-patterns.md)，以及多國語言文件（`zh-Hant`、`en`、`ja-JP`）。
- **v0.3.0 新增能力與 `v0.2.0` 缺陷修正**：[內建認證模組總覽](security/auth-modules/overview.md)（[帳號與登入](security/auth-modules/accounts.md)、[OIDC](security/auth-modules/oidc.md)、[API Key](security/auth-modules/api-keys.md)、[裝置金鑰](security/auth-modules/device-login.md)）、[持久化金鑰庫（`security/keyring`）](security/keyring.md)、[單租戶模式預設](security/single-tenant.md)、[權限定義註冊表與自訂角色](security/authorization.mdx)、[持久化加密設定與組態鎖定](platform/settings.mdx)、[HTTP 安全強化](security/http-hardening.md)與[嵌入式 SPA 託管](security/spa-hosting.md)、[API 版本控管與 OpenAPI](security/api-versioning.md)，以及[18 項 `v0.2.0` 核心審計缺陷修正（`PGL-001`–`PGL-018`）與升級遷移指南](reference/upgrading.md)。
- **v0.4.0 新增能力（分散式基礎設施與 SaaS 營運）**：[Typed／Batch／Ephemeral 快取](platform/cache.md)與[獨立 `platform/cache/redis` 子模組](platform/redis-adapter.md)、[分散式鎖（Memory／PG Advisory Lock／Redis Lua + Fencing Token）](platform/distributed-locks-and-redis.md)、[多維度限流與登入防爆破節流](platform/rate-limiting.md)、[執行期多國語系（VFS + DB 覆寫 + `archguard` 靜態鍵檢查）與租戶時區](platform/i18n-and-timezones.md)、[方案與配額管理（Editions / Plans）](platform/editions-and-quotas.md)、[Blob 容器儲存（Local + 獨立 `platform/blob/s3` + 配額與孤兒 GC）](platform/blob-storage.md)、[稽核 SHA-256 Hash-Chain／驗證後歸檔／查詢匯出](platform/audit-logging.md)與[純標準庫 5 欄位 Cron 排程](platform/jobs.md)，以及 [Outgoing Webhooks（SSRF 防護／簽章輪替）](platform/webhooks-and-sharelinks.md)與[受限分享碼（Share Links）](security/share-links.md)。
- **v0.5.0 新增能力（業務文件模組、工作流與多服務演進）**：[宣告式狀態機與三庫遷移歷史（`platform/statemachine`）](platform/state-machine.md)、[三庫原子序列與租戶自組里程表發號機（`platform/sequence` + `modules/serialnumber` 含 `OverflowTiers`）](platform/serial-numbers.md)、[物件標籤與獨立 ShareLink 橋接（`modules/objecttags`）](modules/object-tags.md)、[物件版本、正規化去重與 Blob 覆寫留版橋接（`modules/objectversioning`）](modules/object-versioning.md)、[DB-Backed 長流程引擎（`modules/workflow`）](modules/workflow-and-saga.md)與[事件驅動 Saga（`modules/processmanager`）](modules/process-manager-saga.md)，以及[簽章跨服務 Context 傳遞](security/http-propagation.md)、[動態定義儲存](platform/dynamic-definitions.md)、[Per-Tenant 獨立資料庫路由](platform/multi-service-and-tenant-db.md)與[實體擴充欄位（`ExtraProperties`）](domain/extra-properties.md)。
- **v0.6.0 新增能力（公鑰帶外認證標準化與稽核四層擴充）**：[公鑰帶外註冊與挑戰—回應認證（`modules/pubkeyauth`，遵循 RFC 10027 Section 6.1.16 並正式取代作廢之 `modules/deviceauth`）](security/auth-modules/pubkey-auth.md)，以及 [`platform/audit` 與 `platform/audit/http` 四層正交擴充（`domain.ExtraProperties`、敏感鍵防護、跨三庫 B-Tree `record_attributes`、多動作／Keyset 遊標與可插拔雜湊鏈）](platform/audit-logging.md)。
- **v0.7.0 新增能力與修復（全模組 UOW 對齊、企業認證／權限／API Key 與離線稽核驗證）**：修復 OIDC `RequireApproval` 漏存 `ExternalLink`、保留當前 Session 改密後修訂號同步與六組 DB Store（`identity`/`oidc`/`pubkeyauth`/`apikey`/`keyring`/`settings`）納入 `persistence/uow` 交易邊界；擴充[選填 Email 與帳號生命週期／動態 TTL／閒置逾時](security/auth-modules/accounts.md)、[企業私網／自簽 CA OIDC 與外接 `StateStore`](security/auth-modules/oidc.md)、[角色名反查／批次計數／原子級聯刪除](security/authorization.mdx)、[公鑰撤銷元資料與 Base64 相容](security/auth-modules/pubkey-auth.md)、[標準 Base62 API Key 前綴設定連動與撤銷原因](security/auth-modules/api-keys.md)，以及[稽核歸檔乾跑預覽與離線雜湊鏈端對端驗證](platform/audit-logging.md)。
- **v0.7.1 統一可 DI 時鐘與靜態反繞過護欄（取代並 `retract v0.7.0`）**：新增零依賴 [`kernel/clock` 統一可注入時鐘與 Host 內建自動注入](fundamentals/clock.md)（全倉 47 組件遷移＋23 處 SQL `now()` 參數化）、[`tools/archguard` 五條時鐘反繞過靜態規則與嵌套子模組動態掃描](reference/archguard-and-anti-patterns.md)，以及[根與子模組 `retract v0.7.0` 與嚴格兩段式發版硬鎖](reference/upgrading.md)（零新增資料庫遷移）。
- **v0.8.0 安全、交易圍欄與防回歸全面加固**：導入 [Creator-bound API Key 即時建立者授權與穩定 Policy 組合（`4920001`）](security/auth-modules/api-keys.md)、[OIDC 信任世代／設定 Revision／Incarnation／實例級 LinkID 圍欄與多來源角色所有權（`4920004`–`4920006`、`4920008`–`4920009`）](security/auth-modules/oidc.md)、[Blob 硬配額帳本／硬上傳租約／晚到寫入圍欄墓碑與 ObjectVersioning 交易墓碑修剪（`4920002`–`4920003`）](platform/blob-storage.md)、PostgreSQL `FORCE RLS` 全覆蓋（`security/policy/database` UOW 外短交易 RLS）與 `postgres.ValidateAppRole` 啟動角色檢查（`4920007`），以及[完整升級與破壞性變更指南](reference/upgrading.md)。
- **v0.8.1 修補版本（零新依賴、零新遷移）**：修復 [`modules/identity` Session 閒置逾時排他截止邊界（`now >= LastSeenAt + IdleTimeout`）與全數驗證通過後才觸達 `TouchSession`](security/auth-modules/accounts.md)、修復 [`modules/identity/oidc` 原樣保留 `IssuerURL` 尾端斜線以符合 OpenID Connect Discovery 1.0 §4.3 精確比對](security/auth-modules/oidc.md)，以及修正 `pangolin new` 範本 `README.md` 版本號渲染與三語系文件同步。
- **v0.8.2 下游產品導入缺口修補與資料鎖／分頁補強（零新依賴、附加索引遷移 `4930001`）**：支援 [`persistence/migration` 跨命名空間預設亂序補跑（`WithAllowOutOfOrder(true)`）與 `CheckModulesCompatibility` 模組完整集合核對](data/migrations.md)、[`application.Runner` 預設 UOW 內授權時機（`AuthzTimingInUOW`）](security/authorization.mdx)、[跨三庫中立列鎖 `RowLock`／誠實能力旗標與 PostgreSQL 交易諮詢鎖 `AdvisoryXactLock`](data/database.md)、[`modules/apikey` Cursor／Offset 分頁（`ListPage`／`ListByCreatorPage` 與 `4930001` 複合索引）](security/auth-modules/api-keys.md)，以及 [`modules/identity/oidc` 嚴格 `ValidateSubject` 驗證並移除靜默 `TrimSpace`](security/auth-modules/oidc.md)。
- **v0.8.3 組織模組修補**　修正 MySQL 後裝 Organization 或 Jobs 的外鍵錯誤，以及 PostgreSQL 專用讀取帳號的權限缺漏。請先閱讀[升級步驟](reference/upgrading.md)。
- **v0.8.5** 修正[有效權限清單](security/authorization.mdx)誤列組織治理已拒絕的權限。
- **v0.9.0 新增能力**：交付[巢狀工作單元與不可變 Value Object（ADR22）](data/value-objects.md)、[選配 Headless OIDC Server 子模組（`modules/oidcserver`，`4940001`）](security/auth-modules/oidcserver.md)、[選配 `kernel/options` 與 `transport/http.Application` Middleware 組裝（ADR24）](security/http-middleware.md)、[選配 MVC／Pages／靜態檔／隔離模板與模組 Web 資源（ADR25）](security/web-resources-mvc-pages.md)、[四層隔離 AI Agent／工具治理／Workspace／多組織 MCP 堆疊（`4950001`–`4950003`）](ai/index.md)、`persistence/ent` 子模組，以及 `modules/identity` 大小寫使用者名稱政策（`4930002`）、原子登入 Session／Refresh、`modules/accountimport`、委託 API Key 天花板稽核與 HTTP Quiesce 503／`BeforeCancel` 優雅停機。
- **v0.9.1 模組安裝修補與真實 `go get` CI Gate（取代並 `retract v0.9.0`）**：重新命名 `design/` 兩份含頓號（`、`）之規劃書以修復 `go get @v0.9.0` 建立模組 zip 失敗的問題、於根模組與全部 8 個可發布子模組宣告 `retract v0.9.0`，並在 CI／Pre-Push／Release 流程加入真實 `go get` 端對端模組下載與套件解析驗證（零新依賴、零新資料庫遷移；見[升級指南](reference/upgrading.md)）。
- **v0.9.2 公鑰認證擁有者帳號即時活性修補（零新依賴、零新遷移）**：修復已停權／非啟用帳號仍能透過 `modules/pubkeyauth` 裝置公鑰通過驗證或發起挑戰／註冊／輪換的缺陷（不含已作廢之 `modules/deviceauth`）。`Config.Accounts` 改為預設 fail-closed 必填（`*identity.Service` 可直接傳入，另提供選配 `Config.Membership` 與顯式退回 `WithoutAccountCheck()`），並新增 `RevokeOwnerKeys` 與收緊 `authorizeUserScope`；詳見[公鑰認證文件](security/auth-modules/pubkey-auth.md)與[升級指南](reference/upgrading.md)。
- **v0.10.0 AI 鐵籠護欄、公開測試工具箱、可自訂 Scope DAG、PG RLS 雙態與網路邊界補完（零新依賴、零新遷移）**：新增[功能與套件選型導覽](getting-started/capability-catalog.md)（自動置頂編入 `llms.txt`）、[選配可 DI UUID（`kernel/uid`）](fundamentals/uid.md)、[PostgreSQL RLS 雙態（`enforced`/`app_only`）與雙向 `reconcile-rls`](data/postgresql.md)、[可自訂／平行 DAG Scope 階層 SPI 與核心模組去硬編碼](security/resource-scopes.md)、[公開整合測試工具箱（`pangolintest`）](reference/testing-harness.md)、[`CORS`／`CSRF`／`SSEEndpoint`／串流上下傳](security/http-middleware.md)、[全模式 API 版本控管（`Path`/`Query`/`Header`）](security/api-versioning.md)、[`platform/httpclient` SSRF／熔斷與 RFC 8693 換證](security/http-propagation.md)、[`tools/archguard` 應用鐵籠與 `pangolin check`](reference/archguard-and-anti-patterns.md)，以及 [`pangolin module add --preset crud` 與 `modules/books/` 範本](reference/cli.md)（已完整包含 `v0.9.2` 修補；見[升級指南](reference/upgrading.md)）。
- **使用邊界**：公開文件僅介紹目前版本實際可執行並經驗證的功能。導入正式專案前，請務必查閱 **[功能相容性與支援邊界](reference/compatibility.md)** 確認各資料庫與模組的支援範圍。

---

## 設計靈感與致謝

panGOlin Framework 是一套獨立維護的 Go 模組化應用框架。在模組化單體架構分層、工作單元（Unit of Work）、多租戶與資源 Scope 隔離、分層設定與功能旗標，以及文件導覽組織等設計上，借鑑了 [ABP Framework](https://abp.io/) 等開源企業級框架的設計理念，謹此致謝。

## 授權條款

panGOlin Framework 採用 **Apache License, Version 2.0** 開源授權（詳見倉庫根目錄的 `LICENSE` 與 `NOTICE`）。使用 `pangolin` CLI 生成的業務應用程式碼歸使用者自行決定授權，僅內附的 `framework/` 套件原始碼沿用 Apache-2.0 與其歸屬聲明。
