---
title: 功能與套件選型導覽
sidebar_label: 功能與套件選型
description: panGOlin Framework 五大高頻架構選型矩陣與九大功能域完整套件清單，含 Go Import 路徑、安裝型態、資料庫遷移與 Scope 隔離行為。
---

# 功能與套件選型導覽（Capability & Package Catalog）

本頁是 panGOlin Framework 的單一權威選型索引，協助工程師與 AI 代理快速選擇合規內建元件、避免重造輪子。

## 五大高頻選型決策矩陣

### 1. 資料存取選型

| 需求情境 | 推薦方案 | 關鍵考量 |
|---|---|---|
| 跨 PostgreSQL / MySQL / SQLite 三庫零外部依賴、框架模組標準 | `github.com/pangolin-framework/pangolin/persistence/database`（`EntityMeta[T]`、`CurrentWithScope`、`After` keyset 分頁） | 原生配合 UOW、`datafilter` 與 `dialect` 佔位符 |
| 強型別 SQL QueryMod 與複雜 JOIN 查詢 | `github.com/pangolin-framework/pangolin/persistence/bob` | 獨立 Go 子模組（另行 `go get`），提供 `ContextualMods` |
| Ent Schema 驅動專案 | `github.com/pangolin-framework/pangolin/persistence/ent` | 獨立 Go 子模組，需搭配 `uow` 邊界 |
| 需要 SQLite / PG / MySQL 可攜遷移與 PG RLS 雙態控制 | `github.com/pangolin-framework/pangolin/persistence/migration` | 支援 `WithPostgresRLS(false)` 與 `reconcile-rls` |

### 2. 身分認證選型

| 使用者／用戶端類型 | 推薦套件 | 說明 |
|---|---|---|
| 人（瀏覽器／App 帳密、Session、JWT、2FA） | `github.com/pangolin-framework/pangolin/modules/identity` | 含 Argon2id、短效 JWT、Refresh 防重放、TOTP 與代入 |
| 無瀏覽器裝置／CLI 公鑰挑戰回應 | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | 純標準庫 Ed25519 認證，取代已棄用之 `modules/deviceauth` |
| 系統對系統／委派腳本（權限天花板） | `github.com/pangolin-framework/pangolin/modules/apikey` | 含建立者權限天花板與 `ScopePolicy`（`exact`/`subtree`/`allowlist`） |
| 防釣魚無密碼 Passkeys / AAL3 MFA | `github.com/pangolin-framework/pangolin/modules/identity/webauthn` | 100% 純標準庫 CBOR/COSE（ES256/EdDSA/RS256）與同步型 `signCount=0` 複製偵測 |
| 企業目錄自動佈建與離職即時斷流 | `github.com/pangolin-framework/pangolin/modules/scim` | 純標準庫 RFC 7643/7644、Entra ID/Okta PATCH 相容與同交易全鏈路撤權 |
| 自建多租戶 IdP / 保護 MCP | `github.com/pangolin-framework/pangolin/modules/oidcserver` | 獨立 OIDC 授權伺服器模組 |

### 3. HTTP 與前端呈現選型

| 互動型態 | 推薦方案 | 說明 |
|---|---|---|
| 純 JSON API 與多版本契約 | `github.com/pangolin-framework/pangolin/transport/http`（`Endpoints`、`TypedQueryEndpoint`、`DecodeQuery`、`NewVersionedRouterWithConfig`） | 支援 `Path`/`Query`/`Header` 單選與三合一、自動編譯 OpenAPI 3.1 DTO Schema |
| 內嵌 SPA 前端與跨來源控管 | `transport/http`（`NewSPAHandler`、`NewCORSMiddleware`） | Fail-closed Origin 白名單、禁止 `*` 併用 `AllowCredentials` |
| 伺服器渲染 HTML 與表單防偽 | `transport/http/mvc`、`transport/http/pages`、`transport/http/views`、`NewCSRFProtector` | 綁定 Session ID 與 `security/keyring` HMAC |
| 單向即時串流 vs 雙向 Hub | `SSEEndpoint` vs `github.com/pangolin-framework/pangolin/modules/realtime` | SSE 無需外部 Broker；SignalR 雙向推播搭配 NATS JetStream |

### 4. 狀態、流程與規則選型

| 情境 | 推薦套件 | 差異 |
|---|---|---|
| 單一聚合根狀態圖與合法轉移 | `github.com/pangolin-framework/pangolin/platform/statemachine` | 輕量生命週期約束 |
| 持久化多步驟等待事件與 SLA 計時 | `github.com/pangolin-framework/pangolin/modules/workflow` | 長流程持久化狀態 |
| 跨服務事件驅動 Saga 與補償 | `github.com/pangolin-framework/pangolin/modules/processmanager` | 非同步分散式協調 |
| 引擎中立三態決策、靜態型別 CEL / DMN 與跨時間規則 | `github.com/pangolin-framework/pangolin/modules/decisions`（含 `cel`、`ai`、`stateful`） | 純標準庫零 CGO；支援三庫 SQL 轉譯與 `modules/workflow/cel` 橋接 |

### 5. 授權與外部動態權限選型（四級決策階梯）

| 需求情境 | 推薦方案 | 說明 |
|---|---|---|
| 外部系統決定角色／能力（Git / K8s / IAM） | `github.com/pangolin-framework/pangolin/security/scope/external` + `policy.RoleResolver` + `RoleTemplateStore` | 首選正路；交易外預取並 HMAC 驗簽，保留 `*policy.GrantAuthorizer` Deny 優先（`--preset scope --authority external`） |
| 動態條件／時段／決策表授權 | `policy.RuleEvaluator`／`BatchRuleEvaluator` 或 `github.com/pangolin-framework/pangolin/modules/decisions/policy` | CEL/DMN 橋接，`Undetermined` 一律 fail-closed |
| 單筆資料列歸屬／狀態判斷 | `policy.ResourcePolicy` | 雙權限 `*.update` / `*.update.any`，僅讀 UOW 內狀態 |
| 外部 OAuth2（無 `id_token`）與機器憑證管理 | `github.com/pangolin-framework/pangolin/modules/externalcred` | 純標準庫 S256 PKCE、`keyring.PurposeExternalCred` 與併發安全刷新 |
| 無法對應 `policy.Registry` 之遺留協定（最後退路） | `external.ProviderConfig.CustomAuthorizeEscapeHatch` | 必填 `CustomAuthorizeReason`；執行期仍強制過 `CheckDelegation` 與 `Restrictions` |

---

## 九大功能域完整套件清單

| 功能域 | Go Import 路徑 | 安裝型態 | 含 `MigrationsFor` | Scope 行為 |
|---|---|---|---|---|
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/ambient` | 核心內建 | 否 | 不可變情境鏈傳遞 |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/app` | 核心內建 | 否 | Host 啟動與 `WithUID`／`WithCache` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/cache` | 核心內建 | 否 | 統一快取 Port、Min-heap 與請求 Memo |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/clock` | 核心內建 | 否 | Host 內建 Singleton |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config` | 核心內建 | 否 | 五層組態、可重排 `Builder`、`EnvSource` 與多來源 `SecretStore` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config/oskeyring` | 核心內建 | 否 | 純 Go 零 CGO 作業系統金鑰圈 `SecretStore` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/di` | 核心內建 | 否 | 顯式可見性 DI |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/module` | 核心內建 | 否 | 編譯期 DAG 拓撲 |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/options` | 核心內建 | 否 | 強型別模組選項 |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/runtime` | 核心內建 | 否 | `StartRoot` 與排空 |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/uid` | 核心內建 | 否 | 選配可 DI UUIDv7/v4 與 Fake |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/vfs` | 核心內建 | 否 | 模組資源疊層 |
| **Domain / App** | `github.com/pangolin-framework/pangolin/domain` | 核心內建 | 否 | 純標準庫 Mixin |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application` | 核心內建 | 否 | `Runner` 與交易政策 |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application/paging` | 核心內建 | 否 | 純標準庫分頁契約、綁定 Cursor 與顯式零反射 DTO 映射 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/uow` | 核心內建 | 否 | `Required`/`RequiresNew`、禁匿名寫入 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/database` | 核心內建 | 否 | 方言中立、`RLSMode` 雙態 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/datafilter` | 核心內建 | 否 | 強制 owner 與軟刪除條件 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/postgres` | 核心內建 | 否 | `enforced` / `app_only` 雙態 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/mysql` | 核心內建 | 否 | 應用層強制隔離 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/sqlite` | 核心內建 | 否 | 純 Go、序列化寫鎖 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/migration` | 核心內建 | 是（`ScopeMigrationsFor`） | Goose 過濾與 `ReconcilePostgresRLS` |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/idempotency` | 核心內建 | 是 | 精確 owner 冪等鍵 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/seed` | 核心內建 | 否 | 方言中立冪等種子 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/tenantdb` | 核心內建 | 是 | 每租戶獨立資料庫路由 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/scopecatalog` | 核心內建 | 是（PG 附加 `4960001`） | 開放式 `resource_scopes` 目錄讀寫 |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/bob` | 獨立子模組 | 否 | 另行 `go get`（強型別 QueryMod + UOW／Filter 橋接） |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/ent` | 獨立子模組 | 否 | 另行 `go get`（Ent SQL Driver + UOW 橋接） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/identity` | 核心內建 | 否 | 認證管線、`KeyScopeConstraint`、匿名讀取 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/authn` | 核心內建 | 否 | JWT 驗證器 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/keyring` | 核心內建 | 是（`database` 子套件） | 密鑰輪替與撤銷 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/pii` | 核心內建 | 否 | 欄位 AES-256-GCM、HMAC 盲索引與受稽核解遮罩 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope` | 核心內建 | 否 | 可自訂／平行 DAG 階層 SPI |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope/hierarchy` | 核心內建 | 是（`4960003`） | 宣告式多父／平行 Scope 階層模組 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope/external` | 核心內建 | 否（選配 `RoleTemplateStore` `4980001`） | Mode C 外部權威、零 DB tx 耦合、HMAC 快照 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/policy` | 核心內建 | 是（`database` 子套件，含 `4980001`） | `GrantAuthorizer`、角色模板、動態 SPI 與 Deny 優先 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity` | 選用模組 | 是（`database` 子套件，`4400001`–`4970006`） | 帳號、Argon2id、Session、Refresh 防重放與 TOTP |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity/webauthn` | 選用模組 | 是（`4970004`） | 純標準庫 WebAuthn / Passkeys（AAL3 MFA） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity/oidc` | 獨立子模組 | 是（`4400002`–`4920009`） | 另行 `go get`（OIDC Client、世代與 `LinkID` 圍欄） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/oidcserver` | 獨立子模組 | 是（`4940001`） | 另行 `go get`（Headless OpenID Provider、DCR／MCP） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/apikey` | 選用模組 | 是（`database` 子套件，`4500001`–`4930001`） | 雙模式 API Key、權限天花板與分頁查詢 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | 選用模組 | 是（`database` 子套件，`4900001`–`4910003`） | RFC 10027 公鑰帶外認證（取代 `deviceauth`） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/accountimport` | 選用模組 | 否 | 離線逐列原子帳號與憑證匯入 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/scim` | 選用模組 | 是（`4970005`） | RFC 7643/7644 目錄佈建（含 `http` 子套件） |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/externalcred` | 選用模組 | 是（`database` 子套件，`4980002`–`4980003`） | 無 `id_token` S256 PKCE OAuth2、機器憑證與併發鎖刷新 |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/tenancy` | 核心內建 | 是（`database` 子套件） | Tenant 解析與單租戶預設 |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/distributed` | 核心內建 | 否 | 版本化 `Envelope` |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/local` | 核心內建 | 否 | 進程內交易事件 |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/outbox` | 核心內建 | 否 | 可靠 Outbox 發佈 |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/inbox` | 核心內建 | 否 | 冪等 Inbox 消費 |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/database` | 核心內建 | 是 | 三庫 Outbox / Inbox |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/http` | 核心內建 | 否 | DLQ 統計／查詢／批次重放控制面 HTTP（無 `modules/*` 依賴） |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/nats` | 核心內建 | 否 | NATS JetStream 配接 |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/modules/realtime` | 選用模組 | 否 | SignalR 即時通訊 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http` | 核心內建 | 否 | CORS、CSRF、全模式版本、SSE、串流上下傳 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/mvc` | 核心內建 | 否 | 選配 MVC 路由與 HTML Endpoint |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/pages` | 核心內建 | 否 | 選配頁面型路由 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/views` | 核心內建 | 否 | 純標準庫隔離 `html/template` 引擎 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/staticfiles` | 核心內建 | 否 | 純標準庫靜態檔案中介層 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/webassets` | 核心內建 | 否 | 模組 Web 資源雙分離 Overlay |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation` | 核心內建 | 否 | 簽章下游傳遞 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange` | 核心內建 | 否 | RFC 8693 OAuth 換證 |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/platform/httpclient` | 核心內建 | 否 | SSRF 防護、熔斷器、冪等重試 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/audit` | 核心內建 | 是 | 必要稽核與雜湊鏈 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/settings` | 核心內建 | 是（`database` 子套件） | 動態 N 層階層設定 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/features` | 核心內建 | 是（`database` 子套件） | Editions、配額天花板交集 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache` | 核心內建 | 否 | Memory 快取 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache/redis` | 獨立子模組 | 否 | 另行 `go get`（隔離 `go-redis/v9` Lua 快取／鎖／限流） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/lock` | 核心內建 | 否 | 分散式鎖與 Fencing Token |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/ratelimit` | 核心內建 | 否 | 含 `DimensionScope` 與父層聚合上限 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/i18n` | 核心內建 | 是（`database` 子套件） | 多語系與租戶時區 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob` | 核心內建 | 是（`database` 子套件） | 物件儲存與孤兒 GC |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob/s3` | 獨立子模組 | 否 | 另行 `go get`（隔離 `aws-sdk-go-v2/service/s3`） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/definitions` | 核心內建 | 是（`database` 子套件） | 動態定義管理 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs` | 核心內建 | 是（`database` 子套件） | 5 欄位 Cron 與背景排程 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs/http` | 核心內建 | 否 | Jobs／Cron 控制面 HTTP（需 `uow.ReadWrite` 稽核） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mail` | 核心內建 | 否 | 中立訊息／傳輸契約、`TransportFactory`、`NullMailer`、`MemoryMailer`（舊版 `SMTPMailer`／`Renderer` 標註 `Deprecated`） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mail/gomail` | 獨立子模組 | 否 | 另行 `go get`（隔離 `github.com/wneessen/go-mail`，零第三方型別外洩） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mailtemplate` | 核心內建 | 否 | `Subject`／自動跳脫 HTML／Text／`standard.layout`、`kernel/vfs`＋`platform/i18n` 與 AST 防護 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/statemachine` | 核心內建 | 是（`database` 子套件，`4800001`） | 聚合根狀態機與歷史紀錄 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/tabular` | 核心內建 | 否 | 零依賴串流 CSV 與公式注入防護 |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/tabular/excel` | 獨立子模組 | 否 | 另行 `go get`（隔離 `excelize/v2` `.xlsx` 串流） |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/sequence` | 核心內建 | 是 | 業務序號發號 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/organization` | 選用模組 | 是 | 企業／組織多層治理 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/serialnumber` | 選用模組 | 否 | 混合進位里程表發號機（複用 `platform/settings`，含 `http` 子套件） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/webhook` | 選用模組 | 是 | Outbound Webhook + SSRF |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/sharelink` | 選用模組 | 是 | 時效分享連結（含 v2 短碼雜湊 `4960006`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objecttags` | 選用模組 | 是 | 多型標籤（`object_id` 為 `string`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectmetadata` | 選用模組 | 是（`4960004`） | 非侵略外掛詮釋資料 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectlocking` | 選用模組 | 是（`4960005`） | WebDAV 風格簽出鎖（僅存 token 雜湊） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectversioning` | 選用模組 | 是 | 多型版本快照 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/notification` | 選用模組 | 是（`4960007`） | 站內通知與強制安全分類偏好 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/mail` | 選用模組 | 是（`4990001`） | 12 項加密／非使用者層 `mail.*` 設定、`platform/jobs` 交易式佇列與 `/mail/*` HTTP |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/mailtemplate` | 選用模組 | 是（`4990002`） | 跨 Scope DB 覆寫、`kernel/cache` 版本戳失效、CAS 試算與 `/mail-templates/*` HTTP |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/filemanagement` | 選用模組 | 是（`4960008`） | 虛擬目錄樹與短 UOW 配額預留 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow` | 選用模組 | 是 | 長流程引擎與動態 JSON 流程圖（`4960009`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/approval` | 選用模組 | 是（`4960010`） | 簽核治理、防自簽與快照雜湊校驗 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/tenantmanagement` | 選用模組 | 是（`4960011`） | Host 專屬租戶主檔與加密 DSN（含 `http` 子套件） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/processmanager` | 選用模組 | 是 | 事件驅動 Saga |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions` | 選用模組 | 是（`4970001`） | 三態決策核心、`MinConfidence` 與脫敏紀錄 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/cel` | 選用模組 | 是（`4970002`） | 純標準庫 CEL / DMN 決策表 / DAG 與 SQL 轉譯 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/stateful` | 選用模組 | 是（`4970003`） | 八類跨時間狀態化規則與兩段組鎖重算 |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/policy` | 橋接套件 | 否 | 決策引擎至 `policy.BatchRuleEvaluator` 橋接（`RestrictOnly`） |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow/cel` | 橋接套件 | 否 | 動態流程分支 CEL 條件橋接 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai` | 選用模組 | 否 | AI 模型契約 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai/openai` | 獨立子模組 | 否 | 另行 `go get`（OpenAI Responses API 轉接，SDK 零外洩） |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aitools` | 選用模組 | 否 | 受權限控管工具呼叫 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiagent` | 選用模組 | 否 | Agent 執行時期 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiworkspace` | 選用模組 | 是 | 動態 Scope 祖先鏈政策解析 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/decisions/ai` | 橋接套件 | 否 | 固定版本 AI 決策提供者與多題批次輸出 |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/mcp` | 獨立子模組 | 否 | 另行 `go get`，支援 `ScopeModeMultiScope` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/pangolintest` | 核心內建 | 否 | 公開整合測試工具箱（真實 SQLite/Goose） |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/archguard` | 核心內建 | 否 | 靜態護欄與 AI 鐵籠模式 |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/vogen` | 核心內建 | 否 | 版本化 Value Object 編解碼生成器（`pangolin vo`） |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/observability` | 核心內建 | 否 | OpenTelemetry 與 `TraceParent` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/cmd/pangolin` | CLI 工具 | 否 | `new`、`module add --preset service\|crud\|scope`、`check`、`secrets`、`vo`、`middleware-check`、`migrate reconcile-rls` |
