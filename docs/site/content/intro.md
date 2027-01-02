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
| 團隊擴編或使用 AI 編碼代理時，容易出現架構漂移、繞過 UOW／權限或亂開影子套件 | **靜態架構護欄與 AI 脈絡供給**：`tools/archguard` 與外部裁判 `pangolin check`（含 `archguard_test.go` 反竄改與零逃生配額）在測試／提交前攔截架構與資料邊界違規；`pangolin new` 內附 4 份 AI 規則檔（`AGENTS.md`／`CLAUDE.md`／Copilot／Cursor），搭配 `llms.txt` 與 `pangolintest` 形成修正閉環 | [架構護欄與反模式](reference/archguard-and-anti-patterns.md) → [功能與套件選型導覽](getting-started/capability-catalog.md) |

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

1. **[安裝與建立專案](getting-started/installation.md)**：建立獨立的 `hello-pangolin` Go 專案並安裝 `panGOlin v0.11.1` 套件。
2. **[第一個應用](getting-started/quickstart.mdx)**：寫出第一個模組並透過 `app.Run` 啟動與優雅停機。
3. **[安排你的應用程式（架構總覽）](concepts/architecture.md)**：先建立全站共用的心智地圖——看懂分層職責、啟動生命週期與單一請求管線。從 v0.9.0 起，也可從[實體](domain/entity.md)與[值物件](domain/value-objects.md)開始，再看[聚合根](domain/aggregate-root.md)如何維護規則、[領域服務](domain/domain-service.md)如何計算折扣、[儲存庫](domain/repository.md)如何保存訂單，以及[領域事件](domain/domain-event.md)如何傳遞結果。最後用[書店結帳實戰](domain/checkout.mdx)把六個概念串成 HTTP API。
4. **[建立可設定的問候服務](tutorials/greeting-application.mdx)**：動手結合 DI 建構子註冊、設定預設值與環境變數覆寫。
5. **[Bookstore 教學](tutorials/bookstore.md)**：啟動真實 PostgreSQL、NATS 與示範登入服務，實際體驗交易、跨租戶 403 攔截與背景事件投影。
6. **[用 CLI 建立自己的 Bookstore](tutorials/generated-bookstore.md)**：改用 `pangolin` CLI 生成可直接開發的獨立專案骨架。
7. **[架構護欄與反模式](reference/archguard-and-anti-patterns.md)／[功能與套件選型導覽](getting-started/capability-catalog.md)**：了解 `tools/archguard`、`pangolin check` 與專案內附的 AI 規則檔如何守住分層、UOW 與權限邊界；若搭配 AI 代理開發，可直接提供站點根目錄的 `llms.txt`（或 `llms-full.txt`）作為上下文。

> **兩種 Bookstore 範例的小提醒**：閱讀教學時請留意區分——
> - **套件內既有範例**（`examples/bookstore`，見 [Bookstore 教學](tutorials/bookstore.md)）：建立書籍回傳 **HTTP 201**，回應 JSON 含 `version` 欄位，並搭配獨立事件 Worker。
> - **CLI 生成的獨立專案**（見 [用 CLI 建立自己的 Bookstore](tutorials/generated-bookstore.md)）：建立與讀取都回傳 **HTTP 200**，回應欄位精簡為 `id` 與 `title`，方便作為新專案的乾淨起點。

已經熟悉基礎、只想直接跑某個功能的範例程式？直接前往 **[套件使用範例總覽](samples/index.md)**。

---

## 版本演進與目前支援現況（v0.12.0-dev）

本分支目前對應開發中版本 **`panGOlin Framework v0.12.0-dev`**；最新已發布正式版為 **`v0.11.1`**。已發布版本（`v0.11.1`、`v0.11.0`、`v0.10.0`、`v0.9.2`、`v0.9.1`、`v0.8.5`、`v0.8.3`、`v0.8.2`、`v0.8.1`、`v0.7.1`、`v0.6.0`、`v0.5.1`、`v0.4.0`、`v0.3.0`、`v0.2.0`、`v0.1.0`）之完整文件保留於上方版本選單；`v0.7.0` 與 `v0.9.0` 已宣告 `retract`，分別由 `v0.7.1` 與 `v0.9.1` 及後續版本取代。

- **v0.1.0** — 核心基座
  - 模組與交易：Root 模組裝配與建構子 DI、組態分層與優雅停機、UOW（`Required`／`RequiresNew`）與 `CommandResult`／`QueryResult`
  - 資料與安全：PostgreSQL／MySQL／SQLite 中立存取、可擴充驗證、多租戶與可選組織治理
  - 事件與工具：Local Event／Outbox／Inbox、持久化 Jobs、OpenTelemetry、分層 Settings／Features／Cache、可選 SignalR 與 `pangolin` CLI
- **v0.2.0** — 跨資料庫工程與三語系文件
  - 資料與組態：[模組資源疊層（`kernel/vfs`）](fundamentals/vfs.md)、[`EnvSource` 命名風格](fundamentals/configuration.mdx)、[Entity-First](data/entity-first.md)、[DataFilter](data/data-filtering-and-queries.md)、[`persistence/bob`](data/bob-adapter.md) 與[資料種子](data/seeding.md)
  - 品質與文件：[架構護欄（`tools/archguard`）](reference/archguard-and-anti-patterns.md)與多國語言文件（`zh-Hant`、`en`、`ja-JP`）
- **v0.3.0** — 內建認證、金鑰庫與 HTTP 安全（含 18 項 `v0.2.0` 修正）
  - 身分與權限：[內建認證模組](security/auth-modules/overview.md)（[帳號](security/auth-modules/accounts.md)、[OIDC](security/auth-modules/oidc.md)、[API Key](security/auth-modules/api-keys.md)、[裝置金鑰](security/auth-modules/device-login.md)）、[KeyRing](security/keyring.md)、[單租戶預設](security/single-tenant.md)與[權限註冊表／自訂角色](security/authorization.mdx)
  - Web 與組態：[加密設定與鎖定](platform/settings.mdx)、[HTTP 安全強化](security/http-hardening.md)、[SPA 託管](security/spa-hosting.md)與 [API 版本控管／OpenAPI](security/api-versioning.md)
  - 缺陷修復：[18 項審計修復（`PGL-001`–`PGL-018`）與升級指南](reference/upgrading.md)
- **v0.4.0** — 分散式基礎設施與 SaaS 營運
  - 快取、鎖與限流：[Typed／Batch 快取](platform/cache.md)與 [`platform/cache/redis`](platform/redis-adapter.md)、[分散式鎖](platform/distributed-locks-and-redis.md)、[多維度限流](platform/rate-limiting.md)
  - 平台服務：[執行期 i18n 與時區](platform/i18n-and-timezones.md)、[方案與配額](platform/editions-and-quotas.md)、[Blob 儲存與 `platform/blob/s3`](platform/blob-storage.md)
  - 稽核與整合：[稽核雜湊鏈與歸檔](platform/audit-logging.md)、[5 欄位 Cron](platform/jobs.md)、[Outgoing Webhooks](platform/webhooks-and-sharelinks.md)與[分享碼](security/share-links.md)
- **v0.5.0** — 業務文件模組、工作流與多服務演進
  - 文件與發號：[狀態機（`platform/statemachine`）](platform/state-machine.md)、[原子序列與發號機](platform/serial-numbers.md)、[物件標籤](modules/object-tags.md)與[物件版本](modules/object-versioning.md)
  - 流程編排：[長流程引擎（`modules/workflow`）](modules/workflow-and-saga.md)與[事件驅動 Saga](modules/process-manager-saga.md)
  - 多服務擴充：[簽章 Context 傳播](security/http-propagation.md)、[動態定義儲存](platform/dynamic-definitions.md)、[Per-Tenant DB 路由](platform/multi-service-and-tenant-db.md)與 [`ExtraProperties`](domain/extra-properties.md)
- **v0.6.0** — 公鑰帶外認證標準化與稽核四層擴充
  - 認證標準化：[`modules/pubkeyauth`（RFC 10027，取代作廢之 `modules/deviceauth`）](security/auth-modules/pubkey-auth.md)
  - 稽核擴充：[`platform/audit` 四層正交擴充（`ExtraProperties`、敏感鍵防護、`record_attributes`、Keyset 遊標）](platform/audit-logging.md)
- **v0.7.x** — 全模組 UOW 對齊與統一 DI 時鐘（`v0.7.0` 已 `retract`，由 `v0.7.1` 取代）
  - `v0.7.0`：六組 DB Store 對齊 UOW，並強化[帳號生命週期](security/auth-modules/accounts.md)、[私網／CA OIDC](security/auth-modules/oidc.md)、[角色反查與級聯刪除](security/authorization.mdx)、[Base62 API Key](security/auth-modules/api-keys.md)與[離線稽核驗證](platform/audit-logging.md)
  - `v0.7.1`：導入零依賴 [`kernel/clock` 統一 DI 時鐘](fundamentals/clock.md)、[5 條時鐘反繞過護欄](reference/archguard-and-anti-patterns.md)與嚴格發版硬鎖
- **v0.8.x** — 安全圍欄、導入缺口修補與列鎖
  - `v0.8.0`：[Creator-bound API Key（`4920001`）](security/auth-modules/api-keys.md)、[OIDC 世代與 `LinkID` 圍欄](security/auth-modules/oidc.md)、[Blob 硬配額租約](platform/blob-storage.md)與 PostgreSQL `FORCE RLS` 全覆蓋
  - `v0.8.1–v0.8.2`：[閒置逾時與 `IssuerURL` 修正](security/auth-modules/accounts.md)、[亂序遷移補跑](data/migrations.md)、[`AuthzTimingInUOW`](security/authorization.mdx)、[三庫 `RowLock`／`AdvisoryXactLock`](data/database.md)與 [API Key 分頁（`4930001`）](security/auth-modules/api-keys.md)
  - `v0.8.3–v0.8.5`：MySQL Organization／Jobs 外鍵與 PG 讀取角色修補，以及[有效權限清單](security/authorization.mdx)修正
- **v0.9.x** — 巢狀工作單元、Web／MVC、OIDC Server 與 AI／MCP（`v0.9.0` 已 `retract`，由 `v0.9.1` 取代）
  - `v0.9.0–v0.9.1`：[Nested UOW 與值物件](data/value-objects.md)、[`modules/oidcserver`](security/auth-modules/oidcserver.md)、[HTTP Middleware](security/http-middleware.md)、[MVC／Pages／Web 資源](security/web-resources-mvc-pages.md)、[AI／Workspace／MCP](ai/index.md)、[`persistence/ent`](data/ent-adapter.md) 與真實 `go get` CI Gate
  - `v0.9.2`：修復 [`modules/pubkeyauth` 擁有者帳號即時活性檢查](security/auth-modules/pubkey-auth.md)（`Config.Accounts` 預設 fail-closed）
- **v0.10.0** — AI 鐵籠、`pangolintest`、Scope DAG 與 PG RLS 雙態
  - 開發體驗：[功能與套件選型導覽](getting-started/capability-catalog.md)（置頂於 `llms.txt`）、[公開測試工具箱（`pangolintest`）](reference/testing-harness.md)、[`--preset crud` 與 `modules/books/`](reference/cli.md)
  - 隔離與資料：[選配 `kernel/uid`](fundamentals/uid.md)、[PostgreSQL RLS 雙態與 `reconcile-rls`](data/postgresql.md)、[可自訂／平行 Scope DAG SPI](security/resource-scopes.md)
  - 邊界與護欄：[`CORS`／`CSRF`／`SSE`／串流上下傳](security/http-middleware.md)、[全模式 API 版本控管](security/api-versioning.md)、[`platform/httpclient` 與 RFC 8693 換證](security/http-propagation.md)、[`pangolin check` 鐵籠護欄](reference/archguard-and-anti-patterns.md)
- **v0.11.0** — 企業合規、業務協作、分散式快取與維運控制面
  - Scope 與合規：[`security/scope/hierarchy`、`persistence/scopecatalog` 與 `--preset scope`](security/resource-scopes.md)、[PII 欄位加密／盲索引與稽核差異](security/pii-and-audit-diff.md)
  - 業務協作與檔案：[物件中繼資料、簽出鎖與分享連結 v2](modules/object-collaboration.md)、[郵件與站內通知](modules/notifications-and-mail.md)、[檔案管理、CSV 與隔離 `platform/tabular/excel`](modules/file-management-and-tabular.md)
  - 審批、快取與維運：[審批流程與動態工作流](modules/approvals-and-dynamic-workflow.md)、[`kernel/cache` 統一快取抽象與 12 條熱路徑快取（ADR27）](platform/cache.md)、[Tenant 管理與 Events／Jobs HTTP 控制面](platform/tenant-management-and-ops.md)
- **v0.11.1** — 缺陷修補（Hotfix）
  - 權威唯讀快照複用：[`security/scope/hierarchy`](security/custom-scope-hierarchy.md) 於 UOW 外解析時透過 `internal/readsnapshot` 跨 `modules/organization` 與 `tenancy/database.Authority.Check` 沿用單一唯讀快照 `*sql.Tx`，消除連線池死鎖與跨交易快照撕裂
  - 單租戶快取相容：[`kernel/cache.Key`](platform/cache.md) 以未匯出 `host` 旗標取代保留分區名稱檢查，支援預設單租戶 `tenancy.DefaultHostTenantID`（`"host"`）且與 `HostKey`（`:h:`）結構完全分離
- **v0.12.0-dev** — 決策與規則、無密碼認證、SCIM 2.0、多來源密鑰、外部授權與分頁 DTO（開發中）
  - 決策與規則引擎：[`modules/decisions`、`cel`、`stateful`、`ai` 與 `modules/workflow/cel`](modules/decisions-and-rules.md)（`4970001`–`4970003`）與[條件分支動態工作流](modules/approvals-and-dynamic-workflow.md)
  - 無密碼與企業目錄：[WebAuthn / Passkeys（`modules/identity/webauthn`，`4970004`、`4970006`）](security/auth-modules/webauthn.md)與 [SCIM 2.0（`modules/scim`，`4970005`）](security/auth-modules/scim.md)
  - 組態與密鑰：[可重排 `config.Builder`、多來源 `SecretStore`、`kernel/config/oskeyring`](fundamentals/secrets.md)與 [`pangolin secrets` CLI](reference/cli-secrets.md)
  - 動態與外部授權（Mode C / ADR-28）：[`security/scope/external`、`RoleTemplateStore`（`4980001`）、`modules/externalcred`（`4980002`–`4980003`）、`modules/decisions/policy`](security/dynamic-and-external-authorization.md)、`--authority external` 與非阻斷 `CheckAuthzDesign`
  - 統一分頁與 Query DTO（ADR-29）：[`application/paging`、Keyset SQL、`DecodeQuery`、`TypedQueryEndpoint`、OpenAPI 3.1 自動 DTO Schema 與 5 模組 `Paged*Store`](data/paging-and-dto.md)

> **使用邊界**：公開文件僅介紹目前版本實際可執行並經驗證的功能。導入正式專案前，請務必查閱 **[功能相容性與支援邊界](reference/compatibility.md)** 確認各資料庫與模組的支援範圍。

---

## 設計靈感與致謝

panGOlin Framework 是一套獨立維護的 Go 模組化應用框架。在模組化單體架構分層、工作單元（Unit of Work）、多租戶與資源 Scope 隔離、分層設定與功能旗標，以及文件導覽組織等設計上，借鑑了 [ABP Framework](https://abp.io/) 等開源企業級框架的設計理念，謹此致謝。

## 授權條款

panGOlin Framework 採用 **Apache License, Version 2.0** 開源授權（詳見倉庫根目錄的 `LICENSE` 與 `NOTICE`）。使用 `pangolin` CLI 生成的業務應用程式碼歸使用者自行決定授權，僅內附的 `framework/` 套件原始碼沿用 Apache-2.0 與其歸屬聲明。
