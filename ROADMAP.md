# panGOlin Framework Roadmap（初稿）

> **文件定位**：本文件記錄 panGOlin Framework 的中長期演進藍圖與版本方向（**規劃項目不等於已交付實作**）。
> 實際已發布版本以根目錄 [VERSION](VERSION) 為準；正式需求、契約與驗收門檻仍以 [實作規範書](design/panGOlin-framework_實作規範書.md) 與 [里程碑規劃書](design/panGOlin-framework_里程碑規劃書.md) 為唯一權威。

---

## 版本與演進原則

- **Minor 版本（`v0.x.0`）採世代主題制**：比照 ABP 等企業級模組化框架的演進節奏，每個 Minor 版本交付一組完整、有感的平台能力或模組群；開發過程在倉庫內拆分為獨立可驗收的 Milestone／工作包推進。
- **Patch 版本（`v0.x.Z`）嚴格只用於修錯**：最尾號僅保留給 Bug 修正與安全修補，不塞入 Roadmap 新功能。
- **正式版發布後主動推進開發版號（`-dev`）**：每次正式版發布完成後，須先向維護者確認下一個預計版號，並於開發主線／功能分支將 `VERSION` 及連動宣告更新為 `<next>-dev`（例如 `0.2.0-dev`、`0.3.0-dev`）；**`main` 上的 hotfix（`v0.x.Z`）不列入此規則**。
- **文件網站可持續演進**：不牽涉 Runtime API 變更的文件修正與多國語言化可隨主線持續更新，並於 Minor 發版時一併定版；自 `v1.0.0` 起官方文件站將歸檔退場過渡期 `0.x` 快照、以 `v1.0.0` 為首個正式版本快照基線，並改採 **`Major.Minor` 世代切版制**（Patch 修錯原位更新不另切快照）。
- **核心不變條件不妥協**：所有新模組皆須遵守顯式依賴注入、受控 `context.Context` / `kernel/ambient` 傳遞、嚴格工作單元與 fail-closed 租戶／Scope 隔離。
- **設定驅動跨資料庫部署（Configuration-Driven Database Portability）**：框架內建模組、Entity Repository 與 Data Seeding 一律採 Entity-First 與方言中立設計（`domain` 能力介面 + 泛型 `datafilter` + `database.EntityMeta[T]` + `seed.EnsureEntities[T, K]`），確保企業應用**不動程式碼即可透過設定直接切換 PostgreSQL / MySQL / SQLite**，方便客戶依環境靈活部署。
- **跨選用模組採橋接模組（Bridge Module）**：各選用模組互不相依、未裝即零感知；跨模組整合（如 `ObjectTags × ShareLinks`、`Blob × ObjectVersioning`、`RateLimiting × Organization`）一律以獨立橋接模組接縫。
- **外部重型 Adapter 採獨立 Go sub-module**：核心 `go.mod` 維持極簡；引入大型第三方 SDK 的可選 Adapter（如 `persistence/bob`、`platform/cache/redis`、`platform/blob/s3`、`modules/identity/oidc`、外部工作流引擎橋接等）以獨立 sub-module 隔離依賴。

---

## 現況基線：`v0.1.0`（已發布）

已完成 M0–M6 核心單體基座與工具鏈（見 [v0.1.0 發布說明](docs/release-notes/0.1.0.md) 與 [驗收紀錄](docs/evidence/v0.1.0.md)）：

- **核心與 DI**：編譯期模組 DAG、可見性 DI（預設私有／顯式 Export）、四層啟動組態、優雅啟停。
- **資料與交易**：`kernel/ambient` 不可變 Copy-on-Write 鏈、`persistence/uow`（`Required` / 平行 `RequiresNew` / `Detach`）、中立 `persistence/database`（PostgreSQL / MySQL / SQLite）、遷移與指令冪等。
- **多租戶與安全**：fail-closed HTTP 管線、`security/{authn,identity,policy,scope}`、`tenancy`、PostgreSQL `FORCE RLS`、可選 `modules/organization` 組織治理。
- **事件與平台**：Local Event、PostgreSQL Outbox / Inbox、NATS JetStream、背景工作（`platform/jobs`）、Audit、Settings、Features、Memory Cache、OpenTelemetry 與 `cmd/pangolin` CLI。

---

## `v0.2.0` — 平台底層補強、即時通訊與 AI 工程護欄

**主題**：把 `v0.1.0` 的骨幹打磨成「工程師好上手、AI 代理不易寫歪、具備 Entity-First 跨三庫資料基座與即時通訊」的完整底盤。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **SignalR 即時推播** | `modules/realtime`（SignalR Hub、逐呼叫授權、租戶隔離、交易提交後推播、官方 JS client 互通） | 已實作（M7） | 已驗證交付（`v0.2.0`） |
| **模組資源疊層（`kernel/vfs`）** | 極薄的 Go 慣用 `io/fs.FS` 疊層器（不照搬 C# 重型 VFS）：各模組以 `Mount(prefix, embed.FS)` 掛載內嵌資源，依 Module DAG 拓撲順序疊加；提供 `OpenAll(path)` 逐層讀取供多語系／範本逐 key 合併，開發期可直接掛 `os.DirFS` 覆寫 | **自建（零外部依賴，純 stdlib `io/fs.FS`）** | 已驗證交付（`v0.2.0`） |
| **Entity-First 與全平台三庫中立化** | 1. 零依賴 `domain` 能力介面與標準 Mixin（`Audited`、`SoftDeletable`、`Versioned`、`Validatable`）、型別安全泛型 `persistence/datafilter`、`database.EntityMeta[T]` 與 `DialectFromConfig`<br>2. 全平台 7 大基礎設施模組中立化（`persistence/migration`、`tenancy/database`、`platform/audit`、`persistence/idempotency`、`events/database`、`platform/jobs/database`、`modules/organization`），不動程式碼即可切換 PostgreSQL / MySQL / SQLite（保留 v0.1.0 PG 專用版相容）並通過真實三庫整合測試 | **自建（零外部依賴）** | 已驗證交付（`v0.2.0`） |
| **可選 `persistence/bob` 業務層 Adapter** | 針對單一資料庫業務專案（特別是 PostgreSQL），提供官方薄整合包：橋接 `uow` + `database.Executor`（於寫入 Hook 補齊 SQLite ReadOnly 寫入意圖把關），並透過 `ContextualMods` 掛載 `datafilter`，提供接近 `IQueryable` 的 `QueryMod` 跨 Service 組合能力與防 DataFilter 逃逸 | **採用 `stephenafamo/bob`（MIT）**，由 panGOlin 提供官方可選 Adapter（不綁死框架核心） | 已驗證交付（`v0.2.0`） |
| **可選的 Config 環境變數命名風格** | `kernel/config` 提供 `EnvSource` 命名風格選項（支援 `.NET` 駝峰 + `__` 不分大小寫、`UPPER_SNAKE`、`__` 全大寫等），維持撞鍵即拒絕啟動的嚴格檢查 | **自建（零外部依賴，純 stdlib）**，不引入 Viper / Koanf | 已驗證交付（`v0.2.0`） |
| **資料種子（Data Seeding）** | 模組與應用初始資料依 Module DAG 相依順序執行；多租戶模式下逐租戶切換受控 `ScopeRef` 並支援冪等重跑，整合 CLI `pangolin seed` | **自建（純框架機制）** | 已驗證交付（`v0.2.0`） |
| **工程護欄與 AI 防禦** | 1. 啟動期／執行期明確可操作錯誤訊息（直接指出原因與修法，維持 HTTP 邊界不外洩內部細節）<br>2. 分層架構與 Raw SQL 逃逸自動測試護欄（`archguard`）<br>3. 防禦文件（反模式清單）與 CLI 專案範本預設內附 `AGENTS.md` | **自建**（架構護欄基於標準 `go/ast` 或 `golang.org/x/tools/go/packages`） | 已驗證交付（`v0.2.0`） |
| **文件套件引用路徑修正與檢查** | 修正文件內過期或不一致的 Go 套件引用路徑，並於 `scripts/` 驗證管線掃描 Markdown Go `import` 比對 `go list ./...` 防止回歸 | **自建（整合進現有驗證腳本）** | 已驗證交付（`v0.2.0`） |
| **文件多國語言化（i18n）** | Docusaurus 文件站補齊多語系（`zh-Hant` + `en` + `ja-JP`），於 `check-versioning.mjs` 加入漏翻／斷鏈檢查 | **採用現有 Docusaurus 內建 i18n** | 已驗證交付（`v0.2.0`） |

### `v0.2.0` 資料存取與 ORM 對應架構決策摘要

- **不綁定重型 ORM，也不做任意 SQL AST 攔截改寫**：GORM 反射黑箱與隱式狀態違背顯式與防 AI 跑偏原則；Ent 接管 Driver/Client/Migration 會架空現有 `persistence/uow` 與 `goose`；攔截 `Executor.Query` 改寫 SQL AST 在無 ORM 多引擎下語意風險過高（CGO、`LEFT JOIN`、CTE）。
- **雙層共存定位（兼顧跨三引擎與 `IQueryable` 組合體感）**：
  - **框架核心與內建模組（跨 PG / MySQL / SQLite）**：共用自建的 `domain` 能力介面 + 泛型 `persistence/datafilter` + 方言中立 `database.EntityMeta[T]` / `WhereBuilder`（建在既有 `database.Dialect` 上），避免 `bob` 三方言型別不互通導致內建模組維護三份程式碼。
  - **業務應用層（單一資料庫專案）**：提供官方可選 `persistence/bob` Adapter，以 `QueryMod` 實現跨 Service 查詢組合並透過 `ContextualMods` 防止 DataFilter 逃逸；同時保留 `sqlc` 與輕量 `EntityMeta[T]` 供自由選擇。
- **防 DataFilter 逃逸雙防線**：95% 查詢走可組合 Query 層自動套用濾鏡；極少數複雜 Raw SQL 則靠 PostgreSQL `FORCE RLS`（守住 Tenant/Scope 安全邊界）+ 顯式逃生口與 `archguard` 靜態掃描（審查含 `deleted_at` 表是否漏條件）。
- **樂觀鎖版號紀律**：延續 `int64` 單調遞增 `Version`（利於 Outbox / Read Model 事件亂序比新舊），強制新建實體從 `version = 1` 起算且 Repository 拒絕 `expected <= 0`，杜絕 Go 零值覆寫陷阱。

---

## `v0.3.0` — 身分認證體系、API 治理與對外整合

**主題**：補齊「人、裝置、系統」三類主體的開箱即用認證模組、權限與設定管理端，以及 API 版本治理。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **帳號與登入模組（`modules/identity`）** | 帳號、角色、自簽短效 Access JWT + **有狀態瀏覽器 Session 與 Opaque Refresh Token 輪替／重放全家族撤銷**、停權即時生效（逐請求查狀態／Revision）、密碼變更撤銷其餘 Session、新帳號待審核佇列（`pending` → `approve`/`reject`）、帳號管理端與本人帳號端點、安全記錄；帳號唯一性可選租戶內唯一或全域唯一 | **模組與 JWT 皆自建**（擴充現有純 stdlib `security/authn/jwt.go` 支援簽發與 `HS256`/`EdDSA`/`ES256`/`RS256`）；密碼雜湊採用 **`golang.org/x/crypto/argon2`**（Argon2id） | 已驗證交付（`v0.3.0`） |
| **Device Key Login** | 借鏡 `porthole` 模式的可選裝置登入模組：客戶端本機產生 Ed25519 金鑰對、瀏覽器核准 URL／QR code／公鑰指紋確認／可選確認碼、Challenge-Response 簽章認證、**以同一裝置金鑰對管理 HTTP 請求（Method + URI + Body + Nonce）簽章呼叫管理 API**、安全輪換與即時撤銷 | **Server 端 100% 自建（純 stdlib `crypto/ed25519`）**；CLI `--qrcode` 隔離在可選 client 子套件（如 `mdp/qrterminal/v3`） | 已驗證交付（`v0.3.0`） |
| **API Key 模組** | 系統對系統呼叫；權限受限於建立者權限範圍內；支援零中斷輪替、即時撤銷（含中斷既有即時連線）與到期提醒 | **100% 自建（純 stdlib）**，對接 `security/identity.Verifier` 與 `security/policy` | 已驗證交付（`v0.3.0`） |
| **帳號安全延伸** | 雙因素驗證（TOTP 綁定／復原碼／依租戶強制）、外部登入（Google／OIDC Auth-Code + PKCE 換發系統 Token、**未綁定帳號引導 `create`/`bind` 連結、動態 Provider 管理與群組角色同步**）、管理員代入（Impersonation，含完整稽核） | • **TOTP（RFC 6238）**：**自建（純 stdlib）**<br>• **外部登入（OIDC）**：**採用 `golang.org/x/oauth2` + `github.com/coreos/go-oidc/v3`**（隔離於獨立 sub-module `modules/identity/oidc`）<br>• **代入（Impersonation）**：**自建**（擴充 `security/identity` `Actor`+`Subject` 與 `audit`） | 已驗證交付（`v0.3.0`） |
| **權限與設定完整化** | • **權限**：ABP 式 `PermissionDefinition`（群組／Scope／父子層級）、多 Provider Grant（`role`／`user`）持久化、自訂角色、權限管理端 API 與建置／啟動期未定義權限碼檢查<br>• **設定**：DB 持久化 Store、AES-256-GCM 加密儲存、**組態鎖定標記（`Locked`）與來源解析鏈（`Chain`）檢視**、清單設定驗證／刪除前保護 Hook、跨節點重載與管理端 API | **100% 自建**（不採用 Casbin；權限碼檢查結合 Module Registry 與 `archguard`；加密設定採純 stdlib AES-256-GCM + `KeyRing` 並預留 `EnvelopeEncryptor` Port） | 已驗證交付（`v0.3.0`） |
| **持久化金鑰庫（`KeyRing` + 可選 DB 自動初始化）** | 統一管理自簽 JWT、加密設定、OIDC 憑證與簽章用途等跨重啟金鑰；除環境變數／外部密鑰服務外，提供**可選 DB-backed 冪等自動初始化 Provider**，讓單一 Binary／SQLite 自架部署零手工配鑰開箱即用 | **100% 自建（純 stdlib + `persistence/database`）**，嚴禁於 API／Log／Audit 外洩金鑰值 | 已驗證交付（`v0.3.0`） |
| **反向代理信任、安全標頭與嵌入式 SPA 伺服（`transport/http`）** | 1. **Trusted Proxy 解析（`ClientResolver`）**：驗證可信代理網段產出不可偽造 Client IP 與 `trusted` 標記（供 Session／限流／稽核共用）<br>2. **安全標頭中介層**：預設 strict CSP、`nosniff`、`Referrer-Policy` 與管理端 `Cache-Control: no-store`<br>3. **嵌入式 SPA Handler**：建於 `kernel/vfs` 之上，支援 History Fallback、content-hashed 資源 immutable cache 與 `index.html` `no-cache` | **100% 自建（純 stdlib `net/http` + `kernel/vfs`）** | 已驗證交付（`v0.3.0`） |
| **單租戶模式 Preset（Single-Tenant / Host-Only）** | 針對無多租戶需求的單組織／自架系統提供開箱即用組裝預設：自動綁定固定 `host` Scope，省去每條路由處理 Tenant Hint，同時維持與多租戶一致的 Schema 保留日後平滑升級路徑 | **100% 自建**（封裝現有 `tenancy`、`security/scope` 與 `transport/http`） | 已驗證交付（`v0.3.0`） |
| **API 版本控管** | 端點宣告版本、同服務並存新舊版、棄用與退場日 Header 回報、OpenAPI 依實際註冊路由分組輸出（框架內建端點不受影響） | **自建**（擴充 `transport/http.VersionedRouter`、RFC 9745 `Deprecation`／RFC 8594 `Sunset` Header 與 `OpenAPIHandler`／`WriteOpenAPIFiles`） | 已驗證交付（`v0.3.0`） |

---

## `v0.4.0` — 分散式基礎設施與 SaaS 營運（已發布）

**主題**：補齊多實例水平擴展與商業 SaaS 營運所需的基礎設施 Adapter 與營運模組。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **快取與分散式鎖** | Typed Cache、租戶隔離與顯式 Host Key、Batch `GetMany`/`SetMany`、Stampede 防護、**短期認證狀態原子儲存（Challenge／Device Registration／節流計數，Memory 與 Redis Lua 同契約雙後端）**；跨實例分散式鎖（逾時、Lease 續租、Fencing Token） | **中立 Port + PG Advisory Lock + Redis Lua 鎖自建**；Redis Client 採用 **`github.com/redis/go-redis/v9`**（獨立 Adapter／可選 sub-module 隔離） | 已交付（`v0.4.0`） |
| **檔案管理（Blob Containers）、用量與配額** | Typed Blob Container（各 Container 獨立綁定 Provider 與多租戶隔離設定）、預設 Fallback Container、兩階段寫入與背景孤兒檔 GC、用量統計與依方案配額卡關 | **Container 註冊表、Local Adapter、生命週期與配額／GC 自建**；S3 相容 Adapter 採用 **`aws-sdk-go-v2/service/s3`**（獨立 sub-module 隔離） | 已交付（`v0.4.0`） |
| **限流（Rate Limiting）與登入防爆破節流** | 固定窗、滑動窗、Token Bucket、依租戶時區切日／月之日曆窗；全域／方案／租戶／組織／使用者多維度分層策略、Endpoint 綁定、標準 Header、可選 fail-open/closed、多實例原子計數，以及**登入防爆破三維度原子預扣指數退避（`(account, source)`／`source`／`account` + 熟悉來源免誤鎖）** | **自建 `platform/ratelimit`**（策略引擎 + Memory 後端 + Redis Lua 原子腳本後端，依賴 Trusted Proxy `ClientResolver`） | 已交付（`v0.4.0`） |
| **進階稽核管理與防篡改（`platform/audit` 延伸）** | 稽核事件分頁查詢與匯出 API、**可選 SHA-256 Hash-Chain 防篡改驗證**、保留期歸檔（寫出歸檔＋逐列校驗＋同交易刪除並寫入邊界事件），以及審計讀取自我稽核與短窗去重 | **100% 自建（純 stdlib + `persistence/database`）**，跨三資料庫支援（SQLite 搭配 `_txlock=immediate` 保序） | 已交付（`v0.4.0`） |
| **Webhook 模組** | 各模組宣告對外事件定義與 Schema（寫進 API 文件）、租戶訂閱管理、雙密鑰重疊輪替、Standard Webhooks 簽章與收端驗簽工具、SSRF 防護、指數退避重試、熔斷自動停用與投遞保留期 | **100% 自建（純 stdlib + 複用 Outbox / Jobs）** | 已交付（`v0.4.0`） |
| **分享碼（Share Links）** | 擁有者對單筆資源發放受限分享碼（資源型別＋ID＋允許動作集合、僅存雜湊）；支援需登入或允許匿名、效期、次數上限、即時撤銷與稽核 | **100% 自建（純 stdlib）** | 已交付（`v0.4.0`） |
| **進階背景排程** | 擴充 `platform/jobs`：支援 5 欄位 Cron（含時區與 DST）、Misfire 策略、多實例選主防重、逐租戶依各自時區與 `ScopeRef` 展開且故障隔離 | **100% 自建（含純 stdlib 5 欄位 Cron Parser）**，不引入 `robfig/cron` | 已交付（`v0.4.0`） |
| **方案與配額管理（Editions / Plans）** | 擴充 `platform/features`：各模組宣告 Feature Group、型別（Toggle/Numeric/Selection）、驗證器與多語系名稱；`Default < Edition < Tenant` 分層解析與 `RequireFeature` 守衛 | **100% 自建** | 已交付（`v0.4.0`） |
| **Runtime 多語系與租戶時區** | 建於 `kernel/vfs` 之上：各模組定義獨立 Localization Resource、支援下游模組依虛擬路徑合併與局部覆寫、Resource 繼承與語系回退鏈、DB 系統／租戶動態覆寫與快取失效、建置期缺翻譯檢查、租戶時區 | **合併引擎、DB 覆寫與 `archguard` 檢查自建**；`Accept-Language` BCP-47 協商採用官方 **`golang.org/x/text/language`**；時區用純 stdlib `time/tzdata` | 已交付（`v0.4.0`） |

---

## `v0.5.0` — 業務文件模組、工作流與多服務演進（已發布）

**主題**：提供企業表單、審批與跨服務拆分的高頻選用模組。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **狀態機（State Machine）** | 宣告式狀態圖（States / Triggers / Guard / 權限 / OnEntry & OnExit）與啟動期圖形檢查；非法轉換回傳結構化原因；狀態變更、遷移歷史與業務資料同一 UOW 交易落盤並發事件；支援反查當前可執行轉換清單 | **100% 自建（零外部依賴）** | 已交付（`v0.5.0`） |
| **發號機（`SequenceCodes` + `SerialNumber`）** | 雙層設計：<br>1. **程式定義序列（`SequenceCodes`）**：如 `M-{yyyy}-{seq:4}`，期間由最細日期欄位自動推導、依租戶時區計算、計數隨呼叫端 UOW 提交或回滾、支援 `Widen`/`Throw` 溢位策略<br>2. **租戶自組里程表發號機（`SerialNumber`）**：結構化片段清單（常值／日期／`CodeSet` 與 `ContextValue` 欄位／數字・英文・自訂符號盤），所有盤等價單一 `int64` 計數、定義存於 Settings（Host G 層／租戶 T 層整棵取代＋Revision 失效） | **100% 自建（純 stdlib + `platform/settings` + `uow`）** | 已交付（`v0.5.0`） |
| **物件標籤（`ObjectTags`）** | 兩張表無 FK（租戶共用標籤目錄＋多型指派）；標籤權限（`View`/`Manage`）與資源可見性嚴格解耦；區分內部存取範圍（`DataAccessScope`）與跨區間分享範圍（`CrossBoundaryAccessScope`，與分享碼走獨立橋接模組）；支援前向篩選、一句 SQL 取整頁標籤（防 N+1）、跨型別反查與定期清孤兒 | **100% 自建**（透過 `QuerySpec` / `persistence/bob` 子查詢對接） | 已交付（`v0.5.0`） |
| **物件版本（`ObjectVersioning`）** | 三張表無 FK（線性序號快照／具名 Label 如 `published`／案件 Pin 引用）；只在明確操作產版（`Commit`/`Publish`/`Restore`）不攔存檔；支援 `CollectionKey` 排序正規化 JSON + SHA-256 去重、樹狀扁平節點 diff、`Reconciler` 子集合對帳還原、依生效時間（As-Of）取版、受保護版本（最新版／Label／Pin／EffectiveFrom）免修剪與週期修剪；檔案覆寫留版採獨立橋接模組 | **100% 自建（純 stdlib + 泛型 `Reconciler`）** | 已交付（`v0.5.0`） |
| **長流程（Workflow）與流程管理（Process Manager / Saga）** | **先定義中立契約**（`IWorkflowRuntime`/`IWorkflowStore`、`IProcessManager`/`IProcessInstance`）：單體多步驟持久化暫停／等待事件與時間／單步退回，以及跨服務事件驅動 Saga（Correlation ID、逾時、補償、同租戶推進） | **中立契約 + 預設輕量 DB-backed 引擎自建**（建於 `uow` + `outbox`/`inbox` + `jobs`）；外部重型引擎（如 Temporal `go.temporal.io/sdk`）保留為**獨立 sub-module 橋接** | 已交付（`v0.5.0`） |
| **多服務部署與進階多租戶** | 1. 下游呼叫安全傳遞原請求身分／租戶／語言／Trace<br>2. **Dynamic Definition Store**：多服務共用平台 DB 時依服務命名空間寫入各自權限／設定／功能／多語系定義，互不覆蓋<br>3. **Per-Tenant 獨立 DB 路由**：共享與獨立 DB 混合部署、有界 Pool Cache 與逐 DB 遷移／種子<br>4. **實體擴充欄位（`ObjectExtensionManager`）**：建於 `domain.ExtraProperties`，不改模組原始碼宣告式擴充欄位與驗證 | **100% 自建** | 已交付（`v0.5.0`） |

---

## `v0.6.0` — 公鑰帶外認證標準化與稽核四層正交擴充

**主題**：新增嚴格遵循 **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment**（RFC 10027 Section 6.1.16）的 `modules/pubkeyauth` 取代作廢的舊版 `modules/deviceauth`，並以通用四層正交架構擴充 `platform/audit` 與 `platform/audit/http`。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **公鑰帶外註冊與挑戰—回應認證（`modules/pubkeyauth`）** | 帶外註冊不回傳確認碼、瀏覽器核准依帳號政策於核准當下產生一次性確認碼（`awaiting_confirmation` → `ConfirmEnrollment` + `*InvalidCodeError{AttemptsLeft}`）、手動公鑰匯入（`ImportKey`）、可設定 `Protocol`（Audience / Domain Tag / 3 標頭 / 編碼）、先驗簽再原子消耗單次 32-byte Challenge、雙重證明輪換、`security/identity.PublicKeyKind`；舊版 `modules/deviceauth` 宣告作廢 | **100% 自建（純 stdlib `crypto/ed25519`）**，跨三資料庫遷移 `4900001_pubkeyauth.sql` | 已交付（`v0.6.0`） |
| **稽核四層正交擴充（`platform/audit` + `platform/audit/http`）** | `Record.Extra`（`domain.ExtraProperties` + `ExtensionManager`）、fail-closed 敏感鍵防護與 `WithExtraRedactor`、`WithEnricher`、同交易 `WithWriteHook`、跨三庫 B-Tree 索引表 `record_attributes`（`WithIndexedProperties`）、多動作 `Actions[]`／`Attributes`／Keyset `Cursor`/`Order`、`ExportWithCursor`、`WithCSVExtraColumns`、`pangolin-audit-v3`、可插拔 `WithEntryHasher`/`WithGenesisHash`/`WithLegacyVerifyHashers`，以及 `platform/audit/http` 自訂標頭／參數／投影選項 | **100% 自建（純 stdlib + `domain.ExtraProperties`）**，附加遷移 `4900002_audit_v060.sql` | 已交付（`v0.6.0`） |

---

## `v0.7.0` — 全模組 UOW 對齊、認證／權限／API Key 企業強化與離線稽核驗證

**主題**：補齊實戰導入回饋的核心缺陷（OIDC `RequireApproval` 連結保存、六組 DB Store 納入 UOW 交易邊界、保留當前 Session 修訂號同步），並在 `v1.0.0` 凍結前完成 `identity`、`oidc`、`policy`、`pubkeyauth`、`apikey` 與 `audit` 的企業營運能力演進。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **核心缺陷修復與六組 DB Store UOW 對齊** | 1. 修復 OIDC `RequireApproval` 情境 `CompleteUnboundCreate` 先落地 `ExternalLink` 再回傳 `ErrAccountPending`<br>2. 六組 DB Store（`identity/database`、`identity/oidc`、`pubkeyauth/database`、`apikey/database`、`keyring/database`、`settings/database`）全面感知 `persistence/database.Current(ctx)`，解決 SQLite `MaxOpen(1)` 死鎖並支援單一 UOW 跨模組原子提交／回滾（`settings/database` 通知延遲至 `uow.Committed`）<br>3. 修復 `ChangePassword`／`RevokeAllOtherSessions` 保留當前 Session（`KeepSessionID`）後既有 Access Token 被誤判撤銷（`BUG-03`） | **100% 自建**，零新第三方依賴 | 已交付（`v0.7.0`） |
| **帳號生命週期、企業 OIDC 與權限管理強化** | `modules/identity` 新增 `AllowOptionalEmail`、`UpdateProfile`/`AdminUpdateAccount`、`DeleteAccount` + `OnAccountDeleted`、`ResetPassword`/`ResetPasswordSystem`、動態 `TTLResolver`、`IdleTimeout`、`SessionTouchInterval` 與自訂權限碼；`modules/identity/oidc` 新增內網／自簽 CA TLS、群組白名單、`RegistrationMode`、可插拔 `StateStore` 與帳號連結查詢／解綁；`security/policy` 新增角色名反查、批次計數、持有人列表與原子級聯刪除 `DeleteRoleCascade` | **100% 自建**，附加三庫遷移 `4910001_identity_optional_email.sql` 與 `4910002_oidc_enterprise.sql` | 已交付（`v0.7.0`） |
| **公鑰認證、標準化 API Key 與離線稽核驗證** | `modules/pubkeyauth` 新增 `RevokeKeyWithReason`、`ListKeysForOwner`、`GetEnrollmentForViewer`、`AllowPaddedBase64`、`AllowEmptyDeviceLabel` 與自訂管理權限碼；`modules/apikey` 升級標準 `<prefix><random>` Base62 格式＋`platform/settings` 連動、`RevokeWithReason`、`ListByCreator`、`AllowEmptyName` 與自訂權限碼；`platform/audit` 新增 `PreviewArchiveBefore`、`ChainReport.ArchivedThroughSeq`/`ArchivedArchiveID` 與 `VerifyArchiveChain` | **100% 自建**，附加三庫遷移 `4910003_pubkeyauth_revoke_meta.sql` 與 `4910004_apikey_revoke_reason.sql` | 已交付（`v0.7.0`） |

---

## `v0.7.1` — 統一可 DI 時鐘（`kernel/clock`）、反繞過靜態檢查與兩段式發版硬鎖

**主題**：正式取代並撤回 `v0.7.0`（於根模組與 4 個可發布子模組 `go.mod` 宣告 `retract v0.7.0` 解決 `sum.golang.org` 雜湊漂移），統一全框架可 DI 注入時鐘與測試確定性，並將反繞過檢查與不可變兩段式發版紀律下沉至靜態護欄與 pre-push 硬鎖。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **統一可 DI 時鐘介面與全倉遷移（`kernel/clock`）** | 零內部依賴 `kernel/clock`（`Clock`／`TimerClock`／`System()`／`*Fake`／`NewSentinelFake()`／`clock.Func`）、`module.Composition.ProvideBuiltIn` 與 `kernel/runtime`／`kernel/app` 內建自動注入；全框架 30 組既有時鐘與 17 個硬寫組件全面遷移；`events/postgres`（14 處）與 `platform/jobs/postgres`（9 處）DML `now()` 全數參數化；消除單元與使用案例測試對牆鐘 `time.Sleep` 的依賴 | **100% 自建（純標準庫）**，零新增第三方依賴、零新增資料庫遷移 | 已交付（`v0.7.1`） |
| **時鐘反繞過靜態護欄（`tools/archguard`）** | 新增 5 條零依賴 AST/SQL 規則（`CLOCK_NO_DIRECT_WALL_CLOCK`、`CLOCK_NO_DIRECT_SLEEP_OR_TIMER`、`CLOCK_NO_INLINE_SYSTEM_CLOCK`、`CLOCK_NO_SQL_WALL_CLOCK`、`TEST_NO_WALL_CLOCK_WAIT`）與嵌套 Go 子模組動態掃描；框架自檢與 `pangolin new` 範本預設全開 | **100% 自建（`go/ast` + `go/parser`）** | 已交付（`v0.7.1`） |
| **不可變 Tag 與嚴格兩段式發版硬鎖（`.githooks/pre-push`）** | 根模組與 4 個子模組宣告 `retract v0.7.0`；`scripts/local_ci.py` pre-push 強制阻擋刪改已發布 tag、同次推送 `main` 與 tag、tag 指向未上 `origin/main` 的 commit，以及根 tag 合併超過 3 個 tag 推送 | **100% 自建**，附完整真實 Git + bare remote 回歸測試 | 已交付（`v0.7.1`） |

---

## `v0.8.0` — Creator-bound API Key、多模組交易圍欄／RLS 全面加固與防回歸治理體系

**主題**：於 `v1.0.0` 凍結前針對認證授權、跨模組交易原子性、併發圍欄、PostgreSQL `FORCE RLS` 與工程防回歸治理進行系統性深度加固（ADR16–ADR20），維持根 `go.mod` 零新增第三方依賴並透過附加遷移 `4920001`–`4920009` 保持歷史遷移不可變。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **Creator-bound API Key 與穩定 Policy 組合（ADR16）** | 持久化 `AuthorityModeIndependentService`/`AuthorityModeCreatorBound`、fail-closed `NewAuthorizer(AuthorizerConfig)`、統一四層父權限拒絕、`scope.MembershipChecker`、`identity.CheckAccountActive`、`jobs.Job.CredentialID` 與 `Store.GetForShare` 線性化重驗 | **100% 自建**，三庫附加遷移 `4920001_apikey_authority_mode.sql` | 已交付（`v0.8.0`） |
| **OIDC 世代／Revision／Incarnation／LinkID 圍欄與多來源角色（ADR17、ADR18、ADR20）** | `CompleteUnboundCreate` 原子 UOW 回傳 `CreateResult`、`ProviderConfig` `Generation`/`Revision`/`Incarnation` 樂觀 CAS、不可變 `ExternalLink.LinkID`＋`RoleOrigin()`＋`Config.LinkTx`＋`VerifyLink` 無角色登入圍欄，以及 `policy.RoleAssignment.Origin`＋`SyncOriginRoles`＋歷史角色明確對帳 | **100% 自建**，三庫附加遷移 `4920004`、`4920005`、`4920006`、`4920008`、`4920009` | 已交付（`v0.8.0`） |
| **Blob 硬配額／硬租約／晚到寫入圍欄與版本交易墓碑修剪（ADR17、ADR18、ADR20）** | 強制配額帳本與 `quotas -> objects` 鎖序、`StateUploading` 硬上傳租約、`AbandonUpload` 所有權確認、`FinalizeOrphan` 圍欄重驗、`Stage`/`Overwrite`/`CollectOrphans` UOW 內 fail-closed、原子 `Replace`/`OverwriteFromStaged`，以及 `objectversioning/blob.PruneCleanup` 共享引用保護＋交易墓碑 | **100% 自建**，三庫附加遷移 `4920002`、`4920003` | 已交付（`v0.8.0`） |
| **PostgreSQL `FORCE RLS` 全覆蓋與全倉安全加固（ADR19）** | `security/policy/database.Store` 全方法經 `withExec` 帶入可信 binding RLS 並單交易提交；`postgres.ValidateAppRole` 啟動角色／表擁有權／RLS 檢查；收斂 `pubkeyauth`/`webhook`/`settings`/`serialnumber` 原子契約；`outbox.Policy` `SendTimeout < Lease`、`inbox.ReceiveWithReject`、`tenantdb.RequireDedicated`、`kernel/di` Singleton 隔離、OpenAPI 3.1.0 路徑防撞與 `archguard` SQL 規則補強 | **100% 自建**，PG 附加遷移 `4920007_jobs_worker_enqueue.sql` | 已交付（`v0.8.0`） |
| **統一累積驗證管線與工程防回歸治理體系** | 單一 `scripts/verify.py` + `deploy/release/manifest.json`；11 項不變量／401 高風險 UC 追溯登錄（`tests/quality/invariants.json`）、`usecase_evidence.py`、`history_regressions.py`（`v0.5.0` 跨程序歷史升級）、`regression_mutations.py`（27 個定向實碼 mutant）、`ucharness` 真實角色分離與 `candidate/**` CI 觸發 | **100% 自建** | 已交付（`v0.8.0`） |

---

## `v0.8.1` — 認證邊界與 CLI 腳手架修補版

**主題**：於 `v0.8.0` 基線上交付零新依賴、零新遷移的精準缺陷修補：收緊 `modules/identity` Session 閒置逾時排他截止邊界與全檢查通過後才觸達、保留 `modules/identity/oidc` `IssuerURL` 尾端斜線以符合 OIDC Discovery 1.0 §4.3 精確比對，並修正 `pangolin new` 範本 `README.md` 版本號渲染與三語系文件同步。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **Identity 閒置逾時排他邊界與觸達時機修復** | `isSessionIdleExpired` 改採排他截止邊界（`now >= LastSeenAt + IdleTimeout`）；`VerifySession`／`checkTokenAccountStatus`／`Refresh` 補齊 `ctx.Err()` 與主體核對並於全數檢查與發證通過後才呼叫 `Store.TouchSession` | **100% 自建**，零新依賴／零新遷移 | 已交付（`v0.8.1`） |
| **OIDC `IssuerURL` 尾端斜線精確比對修復** | `normalizeAndSealProvider`、`HandleCallback` 與 `validateTicketAgainstProvider` 原樣保留並逐字比對 `IssuerURL` 尾端斜線，符合 OIDC Discovery 1.0 §4.3 | **100% 自建**，零新依賴／零新遷移 | 已交付（`v0.8.1`） |
| **CLI 範本 `README.md` 版本渲染與三語系文件同步** | `internal/scaffold` 以 `{{VERSION}}` 動態渲染生成專案 `README.md` 版本號；補齊三語系 `v0.8` 特性與獨立子模組安裝文件 | **100% 自建** | 已交付（`v0.8.1`） |

---

## `v0.8.2` — 下游產品導入缺口修補與資料鎖／分頁補強版

**主題**：於 `v0.8.1` 基線上收斂下游真實產品導入回饋之 5 項框架缺口（ADR21），維持根 `go.mod` 零新增第三方依賴並透過單一附加索引遷移 `4930001_apikey_list_indexes.sql` 保持歷史遷移不可變。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **Migration 跨命名空間補跑與模組完整性檢查** | `migration.WithAllowOutOfOrder(true)` 預設啟用（Goose `WithAllowMissing` + SHA-256 checksum 把關）、`WithTableNames`、`WithLockKey`、`WithRequiredModules` 與唯讀 `CheckModulesCompatibility` | **100% 自建**，零新依賴 | 已交付（`v0.8.2`） |
| **`application.Runner` UOW 內授權時機（`AuthzTiming`）** | 新增 `AuthzTiming`（預設 `AuthzTimingInUOW`，早於冪等重播）讓 DB-backed Authorizer 可於開啟之 UOW 內讀取最新狀態或加鎖，保留 `AuthzTimingBeforeUOW`／`BeforeAndInUOW` 與 A13 雙層檢查契約 | **100% 自建**，零新依賴 | 已交付（`v0.8.2`） |
| **跨三庫列鎖契約與 PostgreSQL 交易諮詢鎖** | `database.RowLock`、`Dialect.RowLockClause`、`QuerySpec.Lock`、`EntitySelect[T].ForUpdate/ForShare/...` 自動路由 `QueryWrite`/`QueryRowWrite`、誠實能力旗標 `RowLockWaitOptions`/`TransactionAdvisoryLock`、`postgres.AdvisoryXactLock` 與 `bob.RowLockGuardMod` | **100% 自建**，零新依賴 | 已交付（`v0.8.2`） |
| **API Key Cursor／Offset 分頁與複合索引** | `apikey.Service.ListPage`／`ListByCreatorPage`（綁定 Scope 與條件之 keyset `Cursor`／有界 `Offset`、`Status`／`Mode` 篩選、雜湊脫敏 `KeyPage`）與 `Store.ListPage` | **100% 自建**，三庫附加遷移 `4930001_apikey_list_indexes.sql` | 已交付（`v0.8.2`） |
| **OIDC `subject` 嚴格驗證（禁止靜默裁切）** | 新增 `oidc.ValidateSubject`（`MaxSubjectLength = 255`，拒絕前後空白與控制字元）並移除解綁與 `DBStore` 所有靜默 `TrimSpace` | **100% 自建**，零新依賴／零新遷移 | 已交付（`v0.8.2`） |

---

## `v0.8.3` — MySQL 欄位定序相容與 Organization 獨立讀取角色修補版

**主題**：補齊 MySQL `utf8mb4_bin` 既有父表新增 Organization／Jobs 之相容遷移與 PostgreSQL `pangolin_scope_authority` 最小權限讀取，並新增 `PANGOLIN_SCOPE_AUTHORITY_DSN` 與 SQLite 獨立唯讀連線池指引。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **MySQL 定序相容遷移與 PG 權限讀取** | 兩個版控相容遷移支援 `utf8mb4_bin` 與可續跑 Organization 安裝；`3100005` 授權 `pangolin_scope_authority` 唯讀 tenant 投影與 RLS 目錄讀取；腳手架支援 `PANGOLIN_SCOPE_AUTHORITY_DSN` | **100% 自建**，零新依賴 | 已交付（`v0.8.3`） |

---

## `v0.8.5` — `EffectivePermissions` 授權器一致性修補版

**主題**：修正 `policy.Manager.EffectivePermissions` 與 `GET /permissions/effective` 忽略注入授權器之問題，零新依賴、零新遷移。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **有效權限清單授權器對齊** | 清單改經注入之授權器過濾，反映組織治理限制與自訂授權規則；授權來源故障中止查詢不回傳局部結果 | **100% 自建**，零新依賴／零新遷移 | 已交付（`v0.8.5`） |

---

## `v0.9.0`／`v0.9.1`／`v0.9.2` — 巢狀 UOW、選配 OIDC Server、Middleware／Options、Web 資源與 AI／MCP 堆疊

**主題**：在維持核心 `go.mod` 零新增第三方依賴的前提下，補齊交易內局部復原與不可變 Domain 值物件（ADR22）、選配 Headless OIDC Server 子模組（ADR23）、選配 `kernel/options` 與 HTTP Middleware 組裝（ADR24）、選配 MVC／Pages／隔離模板與模組 Web 資源（ADR25）、四層隔離 AI Agent／工具治理／Workspace／多組織單一安裝 MCP 堆疊（ADR26）、`persistence/ent` 子模組及多項下游實務強化（`v0.9.1` 修正 `design/` 檔名非 `unicode.IsLetter` 字元導致之 `go get` 打包失敗、撤回 `v0.9.0` 並補上 CI 真實 `go get` 查驗；`v0.9.2` 修補 `modules/pubkeyauth` 強制驗證擁有者帳號即時活性，停權帳號無法再透過裝置公鑰通過驗證或發起註冊／輪換／挑戰，不含已作廢之 `modules/deviceauth`）。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **Nested UOW、不可變 Value Object 與 `vogen`（ADR22）** | `uow.Nested`、`ValueResource`、`NewManagedRoutingManager`、`ManagedFIFO`、`domain.ValueObject`、`tools/vogen`、`statemachine.WithEventProjection`／`NewHistoryRecorder`、`events/outbox.NewPublisherWithAdmission`、`events/nats.CheckPayload` 與 `uow.max_nested_{depth,count}` | **100% 自建**，零新依賴／零新遷移 | 已交付（`v0.9.0`） |
| **選配 OIDC Server（ADR23）** | 獨立子模組 `modules/oidcserver`（`luikyv/go-oidc` 封裝）、Headless 登入／MFA／同意／登出互動契約、管理 API、選配 MCP 與 DCR、`identityadapter`、`upstreamoidc`、`database.CatalogMembership`、`ACRProvider`／`UserInfoClaimsProvider` 與保留既有 JWT 獨立運作 | **獨立子模組**，三庫附加遷移 `4940001_oidc_records.sql` | 已交付（`v0.9.0`） |
| **Middleware 組裝、`kernel/options` 與靜態順序警告（ADR24）** | `kernel/options`、`transport/http.Application`（`Build`／`BuildAround`）、`BindService`／`BindHandler` 與非阻斷 `archguard.CheckMiddlewareOrder`（CLI `pangolin middleware-check`） | **100% 自建**，零新依賴 | 已交付（`v0.9.0`） |
| **MVC、Pages、靜態檔、隔離模板與模組 Web 資源（ADR25）** | `StartRootWithVisitor`／`WithRootVisitor`、`transport/http/{webassets,staticfiles,views,mvc,pages}` 與 HTML／Scoped HTML Endpoint | **100% 自建**（`staticfiles`／`views` 純 stdlib），零新依賴 | 已交付（`v0.9.0`） |
| **AI Agent、工具治理、Workspace 與多組織 MCP（ADR26）** | `internal/jsonschema`、`modules/ai`、`modules/ai/openai`、`modules/aitools`、`modules/mcp`、`modules/aiagent`、`modules/aiworkspace`、`AI_MODULE_ISOLATION` 與 `oidcserver.ProtectMCP` | 核心零新增依賴；重型 SDK 隔離於 `modules/ai/openai` 與 `modules/mcp`；三庫附加遷移 `4950001`–`4950003` | 已交付（`v0.9.0`） |
| **Ent 子模組與下游實務補強** | `persistence/ent` 綁定 UOW、`modules/identity` 大小寫使用者名稱（`4930002`）與登入 Session／Refresh 原子寫入、`modules/accountimport`、委託 API Key 權限天花板與稽核、SQLite 巢狀寫入快速失敗、HTTP Quiesce 503、啟動期 shutdown participant 與 `BeforeCancel` 串流通知 | **自建**（Ent 隔離於獨立子模組） | 已交付（`v0.9.0`） |

---

## `v0.10.0` — AI 反繞過與 Permission 鐵籠、公開測試工具箱、Web／出站網路邊界補完與功能導覽

**主題**：在維持根 `go.mod` 零新增第三方依賴與歷史遷移檔不可變的前提下，優先封死兩類 AI 代理（能力見底主動造假型、便宜行事放棄思考型）繞過框架與偷渡 RBAC `isAdmin` 的所有破口，開放**可自訂與平行權限隔離階層核心 SPI**，提供**高優先 PostgreSQL RLS 可選配雙態模式（`enforced | app_only`，支援受限雲端單一 DB 帳號免 `CREATEROLE` 與舊系統共用 DB 漸進遷移）**，開放下游十行真實整合測試工具箱 `pangolintest`、選配 `kernel/uid` 契約、補齊 Web／全模式 API 版本控管／出站 HTTP 安全韌性基座，並建立三語系功能與套件選型導覽。完整技術細節、實碼破口對照、驗收 Use Cases 與實作防踩坑清單見 **[v0.10 AI 鐵籠護欄、測試工具箱與網路邊界規劃書](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md)** 與 **[可自訂權限隔離階層體系規劃書](design/panGOlin-framework_可自訂權限隔離階層體系規劃書.md)**。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **AI 反繞過鐵籠、Permission 授權防偷渡與 `--preset crud`（`tools/archguard` + `cmd/pangolin`）** | 1. **應用程式鐵籠模式（`EnforceAppArchitecture`）**：`APP_NO_SHADOW_PACKAGES`（禁於 `modules/*` 外私開業務套件，並將腳手架 `books` 示範由 `internal/` 遷入標準 `modules/books/` 消除壞榜樣）、`APP_ENTRYPOINT_INTEGRITY` 與收緊 `AllowRawSQLDirs`、`HTTP_NO_UNBOUNDED_MUX_OR_SERVE`、`GOMOD_NO_COMPETING_STACK`（攔截私引平行 ORM／Router／Config）與 `DIRECTIVE_BUDGET_LOCK`（預設 `MaxEscapeDirectives = 0`，逃生口須於 `pangolin.json` 顯式核准）<br>2. **Permission-based 授權護欄**：升級腳手架預設接妥 `security/policy`（`Registry` + `GrantAuthorizer` + `DefinedPermissions` 靜態檢查，拔除硬寫 `"alice"`）；新增 `AUTHZ_NO_RBAC_BYPASS`（攔截業務碼私造 `IsAdmin`/`HasRole` 或硬比對角色名，保護 Creator-bound API Key 天花板、Explicit Deny 與組織縮限）與 `AUTHZ_ENDPOINT_REQUIRES_POLICY`；內建 `ResourcePolicy`「本人（`*.update`）或特權覆寫（`*.update.any`）」標準雙權限食譜<br>3. **外部裁判與最小阻力正門**：新增 **`pangolin check`** CLI 命令（整合 `pangolin doctor` 與預設 `.githooks/pre-commit`，校驗 `archguard_test.go` 未被刪改或 `t.Skip()`）；實作 **`pangolin module add <name> --preset crud`** 完整合規垂直切片；同步生成 `AGENTS.md`、`CLAUDE.md`、`.github/copilot-instructions.md`、`.cursor/rules/pangolin.mdc`，寫入「先語意對齊再施工」與**反瀏覽器／E2E 驗收造假鐵律**（嚴禁 DevTools／JS 執行期注入改寫行為，強制 Hard Reload ＋ 後端 DB／`platform/audit` 真實落盤對帳與寫碼／唯讀驗收角色分離）。詳見 [v0.10 規劃書 §0–§1、§8](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-1) | **100% 自建（`go/ast` + `cmd/pangolin`）**，零新依賴／零遷移 | 已交付（`v0.10.0`） |
| **可自訂／平行權限隔離階層核心 SPI 與全模組去硬編碼（`security/scope` + `policy` + `settings` + `apikey`）** | 讓下游開發者能自行定義任意名稱、多層深度及**平行矩陣／菱形（Multi-Parent DAG）權限隔離層**並設定平行優先級（如 `git.repo`、`harbor.project`、`workspace.env`、`org.department` × `compliance.zone`）：<br>1. **多模組 `ScopeProvider` 組裝與 Kahn 拓撲優先級線性化 `Ancestry`**：啟動期靜態檢查階層 DAG 無環與平行 `Priority` 無平手歧義；支援執行期實例 `InstancePriority` 覆寫、保證子分支必高於共同祖先（防祖父越級覆寫），並拔除腳手架業務表 `CHECK(scope_kind='tenant')` 實現後期掛載新階層**零 `ALTER TABLE`**<br>2. **全框架去 `org.*` 硬編碼與平行衝突策略**：升級 `platform/settings`（N 層動態解析鏈）、`security/policy.GrantAuthorizer`（`GovernanceOnly` vs `InheritPermissions`、`ParallelDenyWins` 預設交集否決 vs `ParallelPrecedenceOverride` 高優先級覆寫＋`HardRestriction` 硬邊界、`Inheritable` 角色與 `ExtendScopeKinds`）、`modules/apikey`（Project Robot 零膠水自動准入與選配 `Subtree`/`Allowlist`）、`platform/features`（平行雙軸 `Ceiling` 最小值交集）、`platform/ratelimit`（`DimensionScope`）、`modules/aiworkspace`、`modules/mcp` 與 `transport/http.RouteScopeResolver`（Slug 路由解析＋顯式 `Public` 匿名唯讀邊界）。詳見 [可自訂權限隔離階層體系規劃書 §0–§2、§6](design/panGOlin-framework_可自訂權限隔離階層體系規劃書.md#s-1) | **100% 自建（純 stdlib）**，零新依賴 | 已交付（`v0.10.0`） |
| **PostgreSQL RLS 可選配雙態治理與舊專案漸進遷移（`persistence/postgres` + `persistence/migration` + `cmd/pangolin`，高優先）** | 解決託管雲端 PG（RDS／Supabase／Neon 等無 `CREATEROLE` 僅單一 DB Owner 帳號）與舊系統共用同座 PG 漸進搬遷（Strangler Fig，外部舊服務未打 `set_config` 會被 `FORCE RLS` 擋成空集合）之落地阻礙：<br>1. **雙態組態 `database.postgres.rls_mode = enforced（預設）| app_only`**：`enforced` 100% 維持現行 `FORCE RLS`、三角色分離與 `ValidateAppRole`；`app_only` 依賴與 MySQL／SQLite 一致之應用層第一道強制防線（`uow` + `EntityMeta[T]` + `OwnerPredicate` + `datafilter` + `archguard`），全面省去全倉 4 處 `SELECT set_config(...)` 網路往返、`Capabilities().RowLevelSecurity` 誠實回報 `false`、允許單一 Table Owner 帳號啟動並輸出明確稽核日誌<br>2. **免改歷史 `.sql` 之 `WithPostgresRLS(false)` 與姿態把關**：正規 SHA-256 仍以原始不可變 `.sql` 計算，於遷移表額外記錄 `rls_posture`，套用時以 Goose statement 為單位精準濾除 `ENABLE/FORCE RLS`、`POLICY`、三角色 `GRANT` 與 `DO $$` 動態 Policy 區塊；若組態設為 `enforced` 但 DB 實為 `app_only`，啟動期 `CheckCompatibility` / `ValidateAppRole` 第一秒 fail-closed 拒絕啟動<br>3. **雙向平滑切換 CLI `pangolin migrate reconcile-rls --mode=enforced|app_only`**：支援舊專案搬遷完成後零重灌一鍵補齊三角色 `GRANT` 與 `FORCE RLS` 升級為雙重防線，腳手架與 `UC-PGRLS-01`–`UC-PGRLS-05` 完整涵蓋。詳見 [v0.10 規劃書 §7–§8](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-7) | **100% 自建（純 stdlib + `persistence/migration`）**，零新依賴／歷史 `.sql` 零修改 | 已交付（`v0.10.0`） |
| **下游公開測試工具箱（`pangolintest`）** | 解決 `internal/testkit` 僅供框架內部使用之限制，提供下游應用公開零外部服務依賴測試夾具：十行內以記憶體 SQLite（或指定測試 DB）啟動真實 Module DAG、真實 UOW 提交／回滾、真實 Migration、真實 `security/policy` 授權器、`clock.NewSentinelFake()`／`uid.NewFake()`、受控 Principal／Tenant／Organization Context 建構器與 HTTP Endpoint 測試 Client，徹底淘汰手刻假 UOW／假授權 Stub。詳見 [v0.10 規劃書 §2](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-2) | **100% 自建（複用 `persistence/sqlite` + `kernel/runtime` + `kernel/clock`）**，零新依賴／零遷移 | 已交付（`v0.10.0`） |
| **選配可 DI 注入 UUID 契約與測試替身（`kernel/uid`）** | 比照 `kernel/clock` 定位為純選配契約與測試替身工具：提供零依賴 `uid.UUID`（`[16]byte` 大端序＋Text/JSON/`database/sql` 編解碼）、`uid.Generator`（`Effective`／`Func`）、吃容器 `clock.Clock` 之單調遞增 **RFC 9562 UUIDv7** `NewV7(clk)`（消除隨機 UUID B-Tree page split）、`NewV4()` 與確定性 `NewFake(...)`（由 `kernel/runtime`／`kernel/app` 提供預設 Singleton 注入）。**不設 `archguard` 強制規則、不變動框架既有 `<prefix>_...` 字串 ID 與多型 `object_id` `string` 契約**。詳見 [v0.10 規劃書 §3](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-3) | **100% 自建（純 stdlib + `kernel/clock`）**，零新依賴／零遷移 | 已交付（`v0.10.0`） |
| **Web 安全、全模式 API 版本控管與受控串流端點補完（`transport/http`）** | 1. **Fail-closed `CORS` 中介層**：嚴格 Origin 白名單、`Vary: Origin`、預檢快取，啟動期拒絕 `*` 搭配 `AllowCredentials: true`<br>2. **通用 Session `CSRF` 驗證器與表單／標頭輔助**：結合 `Sec-Fetch-Site` Fetch Metadata 與 Session-bound HMAC Token，直接對接 `CookieCredentials`、`mvc`、`pages` 與 `HTMLCommandEndpoint`<br>3. **API 版本控管補齊 `Path`／`Query`／`Header` 單選與組合解析（`VersionedRouter` 演進）**：完整支援 **`Path`（`/api/v1/...`）、`Query String`（如 `?api-version=v2`）與 `HTTP Header`（如 `X-API-Version` / `API-Version`）** 單一模式或三合一組合啟用；開啟非路徑來源或未指定版本預設策略時，自動雙掛共用同一受保護 Endpoint Handler 之無版本基礎路由（啟動期靜態攔截業務首段路徑與版本名撞名）；多來源版號不一致時 **fail-closed 回 `400 AMBIGUOUS_API_VERSION`**；未帶版號支援 `UnspecifiedPolicy`（預設 `Reject` 回 `400` 附 `API-Supported-Versions`、向後相容固定 `DefaultVersion("v1")`，或顯式開啟 `LatestActive`）；啟用 Header 自動注入 `Vary` 防快取串版，並依 `PrimaryLocation` 輸出不重複之分版 OpenAPI 3.1<br>4. **通用 `SSEEndpoint` 與串流檔案端點**：將受控 SSE 提煉為 `transport/http` 標準端點（完整經認證／租戶／Scope／授權管線、短交易 `StreamOperation` 防占死 DB Pool、`ResponseController` 寫入期限、`TimerClock` 心跳與 `ServerParticipant` 優雅排空），並補齊不爆記憶體之受控 Multipart 串流上傳與二進位串流下載端點。詳見 [v0.10 規劃書 §4、§8](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-4) | **100% 自建（純 stdlib `net/http` + `kernel/clock`）**，零新依賴／零遷移 | 已交付（`v0.10.0`） |
| **出站 HTTP 韌性客戶端與下游換證（`platform/httpclient` + `propagation/tokenexchange`）** | 統一提煉出站 `http.RoundTripper` 韌性管線：防 DNS Rebinding 之 SSRF 守衛、基於 `clock.TimerClock` 的有界退避重試與 `Retry-After` 解析、Circuit Breaker、單次嘗試與總體 Timeout 預算、W3C `traceparent` 傳遞與敏感 Header／URL 日誌脫敏；內附純標準庫 **RFC 8693 OAuth 2.0 Token Exchange** 下游換證處理器（SHA-256 雜湊鍵短效快取、fail-closed 絕不退回原 Token、禁 Redirect）。詳見 [v0.10 規劃書 §5](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-5) | **100% 自建（純 stdlib `net/http` + `kernel/clock`）**，零新依賴／零遷移 | 已交付（`v0.10.0`） |
| **官方文件《功能與套件選型導覽》與 `llms.txt` 決策地圖** | 於 Docusaurus 頂層（`zh-Hant` / `en` / `ja-JP`）與根目錄 `README.md` 新增《功能與套件選型導覽》，提供資料存取／認證／Web 呈現／流程規則四大情境選型決策表與 9 大功能域完整套件索引（明列核心／選用／獨立 sub-module／橋接、DB 遷移與 Scope 行為），自動編入 `llms.txt` 置頂區防止開發者迷路與 AI 重造輪子，並由 `check_docs_imports.py` 持續校驗。詳見 [v0.10 規劃書 §6.1](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-6) | **自建（整合既有 Docusaurus i18n 與 `llms.cjs` 管線）** | 已交付（`v0.10.0`） |

---

## `v0.11.0` — 欄位級個資合規、高頻企業協作模組群與 SaaS 維運控制面

**主題**：合併交付**下游開發者自建權限隔離階層套件（`security/scope/hierarchy` + `--preset scope`）**、受監管企業與跨行業 B2B 系統必備的欄位級個資加密／盲索引／遮罩、物件協作三模組（外部中繼資料、簽出編輯鎖、跨區間短碼與匿名會期分享）、多通道通知中心、虛擬檔案目錄與表格串流匯入匯出、長流程動態配置／逾時補強與人工雙人覆核簽核，以及支撐 `pangolin-ui` 的租戶與佇列／排程運維控制面（跨三庫附加遷移規劃於 `4960xxx` 區間，嚴格維持 `< 5000000`）。完整資料契約、候選扣除依據與跨三庫防踩坑清單見 **[v0.11 企業合規、業務協作與維運控制面規劃書](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md)** 與 **[可自訂權限隔離階層體系規劃書](design/panGOlin-framework_可自訂權限隔離階層體系規劃書.md)**。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **開發者自建權限隔離階層套件、CLI `--preset scope` 與雙平台全鏈路驗收（`security/scope/hierarchy` + `persistence/scopecatalog`）** | 1. **雙模式自建階層套件**：支援**模式 A 領域自管型**（開發者以自有業務表如 `projects`/`repositories` 搭配 `hierarchy.NewProvider` + `scopecatalog`，30 行接齊同交易 UOW 重用、整棵祖先 DAG 版本與優先級 HMAC 快照簽章、Project Robot 自動准入與 `Public/Internal/Private` 可見性）及**模式 B 宣告式純隔離層**（`hierarchy.NewDeclarativeModule` + CLI **`pangolin module add <name> --preset scope`**）<br>2. **組織模組無縫並存與 PG 權限補正**：升級 `modules/organization` 支援與任意開發者自訂子層／平行層並存註冊及多方 `scope.UseChecker` 刪除保護；新增附加遷移開放 `pangolin_scope_authority` 讀取中立 `resource_scopes` 與 `aiworkspace` 父層策略 RLS<br>3. **18 組正式 Use Cases 與雙平台旅程驗收**：完整通過 `UC-SH-01`–`UC-SH-18`（含後期零 `ALTER TABLE` 掛載、Repo 跨父節點搬移、菱形平行優先級線性化、平行 `DenyWins` / `PrecedenceOverride`）及 `JRN-SH-01`（Harbor Project + Project Robot）、`JRN-SH-02`（GitHub Repo + 4 層 Env）真三庫驗收與 `INV-SH-001`–`INV-SH-009` 登錄。詳見 [可自訂權限隔離階層體系規劃書 §3–§6](design/panGOlin-framework_可自訂權限隔離階層體系規劃書.md#s-3) | **100% 自建（純 stdlib + `persistence/database`）**，跨三庫附加遷移 `4960001`–`4960003` | 已交付（`v0.11.0`） |
| **欄位級個資保護與修改前後差異稽核（`security/pii` + `platform/audit`）** | 1. **版本化加密欄位與 HMAC 盲索引（Blind Index）**：建於 `security/keyring` 之 `ValueObject`／SQL Codec（帶金鑰版號前綴與 AAD 防剪貼重放、支援無停機輪替重加密），搭配跨三庫可走 B-Tree 精確查詢（`WHERE col_bidx = ?`）之確定性 HMAC 盲索引<br>2. **權限驅動資料遮罩（Data Masking）**：預設輸出遮罩格式，僅在通過 `policy.Require(..., "*.unmask")` 時解遮罩並強制於同交易寫入 `platform/audit` 查閱紀錄<br>3. **顯式欄位變更 Diff 稽核輔助**：於 `platform/audit` 提供非反射黑箱之修改前後欄位差異快照建構器（自動遮罩機敏欄位），滿足內稽內控變更明細查核。詳見 [v0.11 規劃書 §1、§9](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-1) | **100% 自建（純 stdlib + `security/keyring` + `platform/audit`）**，零新依賴 | 已交付（`v0.11.0`） |
| **企業物件協作三模組（`objectmetadata`、`objectlocking`、`sharelink` 跨區間強化）** | 統一維持多型 `object_id` 為 `string`（`TEXT`/`VARCHAR(128)`）契約並啟用 PostgreSQL `FORCE RLS`：<br>1. **外部中繼資料（`modules/objectmetadata`）**：單表無 FK，供非擁有者（ERP 對照、同步游標、管理註記）掛載 `namespace + key -> string(<=500)` 且**不觸動目標聚合根版號與事件**；支援宣告式驗證、單句 `EXISTS` 反查、整頁取值與殘留清理（[§2](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-2)）<br>2. **業務簽出編輯鎖（`modules/objectlocking`）**：WebDAV 式一次性隨機 Token（僅存 SHA-256 雜湊、到期、持有者）、`X-Lock-Token`／Ambient 出示（背景任務自動清空）、`Break` 強制解鎖告警、`domain.Lockable` + `EntityMeta[T]` 單句 SQL 原子比對防覆寫，以及 `objectversioning/objectlocking` 簽入留版橋接（[§3](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-3)）<br>3. **資源分享進階補強（`modules/sharelink` v2）**：Crockford Base32 短碼／換碼＋`ratelimit` 失敗出示防猜測、無狀態 `keyring` 封裝匿名訪客 `HolderKey`、`CrossBoundaryAccessScope` 單句 SQL 合成＋防再委派 `Suspend`，以及獨立 `sharelink/organization` 跨組織非成員持碼存取與 `propagation` 轉送橋接（[§4](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-4)） | **100% 自建（純 stdlib + `persistence/database` + `keyring` + `ratelimit`）**，跨三庫遷移 | 已交付（`v0.11.0`） |
| **多通道通知中心與交易信件／IM 投遞（`platform/mail` + `modules/notification`）** | 1. **`platform/mail`**：純標準庫 `net/smtp`（支援 STARTTLS／隱式 TLS 與 CRLF 注入防護）、開發與測試用記憶體／Mailpit 攔截器，以及結合 `kernel/vfs` 與 `platform/i18n` 的多語系信件／文字範本渲染（雲端 SES／SendGrid 留作獨立可選 sub-module）<br>2. **`modules/notification`**：三庫中立站內通知信箱（未讀計數、單筆／全部已讀、嚴重度分類、使用者每通道訂閱偏好），經 `events/outbox` + `platform/jobs` 非同步可靠投遞外部通道（Email／Slack／Teams／Webhook），並提供 `modules/notification/realtime` 橋接交易提交後即時推播。詳見 [v0.11 規劃書 §5](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-5) | **核心 100% 自建（純 stdlib）**，跨三庫遷移 | 已交付（`v0.11.0`） |
| **虛擬檔案目錄管理與表格串流匯入匯出（`modules/filemanagement` + `platform/tabular`）** | 1. **`modules/filemanagement`**：建於 `platform/blob` 與 `platform/features` 之上，單表統一管理虛擬資料夾樹與檔案（同層不分大小寫唯一命名、改名／搬移子樹不動物理 Blob、Breadcrumb／虛擬路徑反查、垃圾桶 `rootsOnly` 子樹收斂與同批次遞迴還原、非交易串流上傳＋獨立短 UOW 配額預留 `Reservation` 回 `403` 防重傳、**上傳掃毒／檔案 Magic Header 檢驗 Hook**、預簽名直傳 Port，以及 `objectversioning` 與 `sharelink` 橋接）<br>2. **`platform/tabular`**：零依賴泛型串流匯入／匯出契約＋純標準庫 CSV（內建 `=,+,-,@` 公式注入防護、逐列欄位型別驗證 `RowError` 回報、大檔轉 `platform/jobs` + `platform/blob` 非同步匯出）；`.xlsx` 讀寫隔離於獨立子模組 `platform/tabular/excel`。詳見 [v0.11 規劃書 §6、§9](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-6) | **核心 100% 自建**；Excel 採用 **`github.com/xuri/excelize/v2`**（隔離於獨立 sub-module `platform/tabular/excel`），跨三庫遷移 | 已交付（`v0.11.0`） |
| **長流程動態配置／SLA 逾時補強與人工雙人覆核簽核（`modules/workflow` 演進 + `modules/approval`）** | **不重造第二套流程狀態機**，先強化既有 `modules/workflow` 再於其上疊加薄層簽核治理：<br>1. **`modules/workflow` 動態配置與 `WaitForEventWithTimeout`**：與程式碼 `NewDefinition` 雙軌並存，新增三庫 `pangolin_workflow.definitions` 宣告式流程圖（支援 Host 範本與租戶／Scope 配置；**嚴禁任意腳本防 RCE**，副作用與補償一律綁定編譯期註冊於 `ActivityRegistry` 之具名 Go Handler；發佈期靜態驗證已註冊 Activity、無孤立節點與防無 `Wait*` 同步死迴圈），並於 `instances` 附加 `definition_version`（程式碼定義為 `0` 相容）釘死開單版本確保線上改版不破壞進行中實例與 `StepBack`；複用既有 `wait_event_*` 與 `next_wake_at` 欄位及 `wf:inst -> wf:ev` 鎖序實作 **`WaitForEventWithTimeout`** 原子裁決事件通關或 SLA 逾時轉移（催辦／升級／退回）；官方文件同步提供不建簽核表之輕量雙人覆核標準食譜（`workflow` + `policy.ResourcePolicy` + `objectlocking`）<br>2. **`modules/approval` 人類簽核治理薄層**：底層狀態推進與 SLA 計時直接複用 `workflow.Runtime`，專注負責：(a) `approval_tasks` 待辦收件匣索引表（高效查詢「待我簽／我代理／我發起」）；(b) **`Maker != Checker` 強制禁自審守衛**（穿透休假職務代理人 Delegation 鏈防代理自審）；(c) 單簽／會簽／比例決（Quorum `N-of-M` 計票去重達標才向 `workflow` 發通關事件）與執行期臨時加簽／轉派；(d) 送審單據快照 SHA-256 Hash 校驗，並以獨立橋接包對接 `objectlocking`、`objectversioning` 與 `notification`。詳見 [v0.11 規劃書 §7、§9](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-7) | **100% 自建（擴充既有 `modules/workflow` + `security/policy` + `platform/audit`）**，跨三庫附加遷移 | 已交付（`v0.11.0`） |
| **Host 租戶生命週期管理與跨三庫佇列／排程運維控制面（`modules/tenantmanagement` + `events`/`jobs` Admin）** | 1. **`modules/tenantmanagement`**：Host 端租戶主檔 CRUD（穩定 ID＋可改名、軟刪除不釋出名稱防子網域／外部參照劫持）、停用經 UOW `Committed` 主動失效快取即時斷流（下一請求與名下 API Key 立即 `403`，含防查無穿透之負快取）、加密專屬 DSN 管理（對接 `persistence/tenantdb` + `keyring`）、`ExtraProperties` 擴充與建立租戶 Outbox 事件（觸發新租戶自動 Migration＋`persistence/seed`）<br>2. **佇列與排程運維管理 API**：跨三庫中立之 Outbox／Inbox／Jobs 積壓統計、死信（DLQ）明細查詢、受授權且同交易寫入 `platform/audit` 之單筆／批次死信重送、執行中／待執行 Job 取消，以及 Cron 排程暫停／恢復／立即觸發之版本化管理 API（直接支撐 `pangolin-ui` 維運面板）。詳見 [v0.11 規劃書 §8、§9](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-8) | **100% 自建（純 stdlib + `persistence/tenantdb` + `events/database` + `platform/jobs/database`）**，跨三庫遷移 | 已交付（`v0.11.0`） |
| **分散式快取統一抽象與熱路徑效能修正（`kernel/cache` + `redis.Module`，ADR27）** | 統一 `kernel/cache.Store`／`SetNXStore`（`LoadEpoch`）Port、Host 內建 DI 注入（`app.WithCache`／`Options`／`cache.require_distributed`、`foundation` 接線 `ScopedCache`／`CachedGrantStore`／memo-only `CachedAuthority`）、HTTP／jobs／inbox `WithRequestMemo` 入口、`persistence/uow` 交易感知快取輔助（`InWriteTransaction` 含 RW root 內 RO child／`AfterCommit`／`CacheReadThrough`／`CacheReadStamped`／`CacheInvalidateAfterCommit`）、`platform/cache.NewScoped`（SHA-256 `AuthorityRevision` 與 `pver` O(1) 失效）、`platform/cache/redis`（`NewKernelCache`／`Module` 保留宿主 `CacheOptionsKey`），並接線 `keyring`、`identity`、`apikey`、`tenancy`（`InvalidateTenantMembership`）、`organization`、`scope/hierarchy`（預設關閉 `AllowCrossRequestAdmitCache`、Seqlock 驗證）、`policy`（`ListGrantsForPermission`）、`settings`、`features`、`i18n`、`tenantmanagement`、`tenantdb` 十二條熱路徑（零密鑰外洩、O(1) 版本戳／Epoch 失效、零新增遷移與根依賴） | **100% 自建**；Redis 隔離於獨立 sub-module `platform/cache/redis` | 已交付（`v0.11.0`） |

---

## `v0.12.0` — 引擎中立決策層、靜態型別 CEL／狀態化規則引擎與高階企業身分治理

**主題**：於 `v1.0.0` 契約凍結前完成高複雜度企業決策評估層、零外部依賴靜態型別 CEL 規則引擎（含 DMN 決策表、平行決策圖與三庫 SQL 轉譯）、八類跨時間狀態化條件引擎，並補齊核心已預留接縫的 WebAuthn / Passkeys 防釣魚認證與 SCIM 2.0 企業目錄即時同步（跨三庫附加遷移規劃於 `4970xxx` 區間，嚴格維持 `< 5000000`）。完整引擎契約、狀態機鎖序與互通性防踩坑清單見 **[v0.12 決策規則引擎與高階企業身分規劃書](design/panGOlin-framework_v0.12%20決策規則引擎與高階企業身分規劃書.md)**。

| 項目 | 目標內容 | 實作策略（自建 / 採用套件） | 狀態 |
|---|---|---|---|
| **引擎中立決策核心與脫敏決策紀錄（`modules/decisions`）** | 1. `DottedName`（`<=150`）決策宣告、強型別／動態／批次 `Evaluator`、啟動期 Provider 與輸入輸出 JSON Schema 一次完整對照檢查<br>2. **三態結果語意**：`Determined` / `Undetermined` 搭配 9 種標準錯誤碼（`ProviderUnavailable`、`ModelNotFound`、`InvalidInput`、`TypeMismatch`、`ParseError`、`Timeout`、`LowConfidence`、`ProviderFatal`、`General`），**無法判斷絕不靜默當成 `false`**；支援 `MinConfidence` 門檻與 `kernel/ambient` 巢狀 `ParentDecisionID`／剩餘期限傳遞<br>3. **多租戶版本解析鏈**：`ModelResolver`（可依 `platform/features` 方案動態指派）→ 租戶已發佈 → Host 已發佈 → 程式碼預設<br>4. **決策紀錄（`modules/decisions/database`）**：支援 `All` / `UndeterminedOnly` / `None` 政策、遞迴敏感欄位遮罩（`***`）與二進位 `{sha256, length}` 摘要、維持 `string` `DecisionID` 契約，並以脫離外層交易鎖之獨立短 UOW 非阻塞寫入（防 SQLite 單寫死鎖且確保外層業務回滾不遺失失敗決策軌跡）。詳見 [v0.12 規劃書 §1、§6](design/panGOlin-framework_v0.12%20決策規則引擎與高階企業身分規劃書.md#s-1) | **100% 自建（純 stdlib + `internal/jsonschema` + `kernel/ambient`）**，跨三庫遷移 | 已交付（`v0.12.0`） |
| **自建靜態型別 CEL 規則引擎與 AI 決策橋接（`modules/decisions/cel` + `modules/decisions/ai`）** | 1. **靜態型別 CEL 子集編譯器**：不引入重型 ANTLR／Protobuf 依賴，依輸入 JSON Schema 於儲存期完成型別檢查、位置診斷（JSON Pointer＋行欄／列欄）、靜態成本預算上限（`MaxCost`／長度／深度）與 Go 原生 RE2 線性不回溯 `matches`，以官方 `cel-expr/cel-conformance` 選定子集與 `Fuzz*` 驗證<br>2. **三種規則集與版本治理**：單一運算式、**DMN 決策表**（一元測試格、`Unique`/`Any`/`First`/`RuleOrder`/`Collect` 彙總、儲存期靜態**重疊與缺口分析**）、**平行決策圖**（三道防循環）；不可變草稿版本、發佈與回滾強制通過測試案例關卡，可轉查詢布林規則之三庫 `PredicateSQL` / `EntitySelect[T]` 嚴格等價子集轉譯（含 `NULL` 三值與 `LIKE` 跳脫防呆），以及獨立橋接包對接 `modules/workflow` 動態分支條件<br>3. **AI 決策橋接（`modules/decisions/ai`）**：遵守 `AI_MODULE_ISOLATION` 橋接 `modules/ai`／`modules/aiworkspace`，支援固定模型版本問題集、多題一次請求（`Choice`／`Score`／`Binary`）、信心度門檻攔截與可選型別化決策模型 HTTP 協定 Adapter。詳見 [v0.12 規劃書 §2、§6](design/panGOlin-framework_v0.12%20決策規則引擎與高階企業身分規劃書.md#s-2) | **100% 自建（純 stdlib + 複用 `modules/ai`）**，跨三庫遷移 | 已交付（`v0.12.0`） |
| **跨時間狀態化條件引擎（`modules/decisions/stateful`）** | 結構化時間語意層（條件本身委由 `modules/decisions` 評估），完整涵蓋八類規則（State-based、Event-based、失聯 `absentFor`、持續 `for`、窗口計次 `window`、跨對象分組關聯 `groupBy`+`minSubjects`、防抖恢復 `clear`）：固定 `Inactive / Pending / Active` 狀態機、支援 `ProcessingTime` 與 `EventTime` 亂序保護、**兩段分區鎖實表重算一致性**（對象鎖 UOW 更新 → 同交易 `events/local` 觸發組鎖 `COUNT(*)` 重算同組 Active 數防累加漂移 → 同交易 `events/outbox` 發佈帶轉換序號冪等鍵之 `ConditionStarted` / `ConditionEnded` 事件）、`kernel/clock` 每租戶 `DueAt` 到期掃描 Worker 與無副作用記憶體模擬 `Simulate`。詳見 [v0.12 規劃書 §3、§6](design/panGOlin-framework_v0.12%20決策規則引擎與高階企業身分規劃書.md#s-3) | **100% 自建（複用 `modules/decisions` + `platform/lock` + `uow` + `events/local` + `events/outbox` + `platform/jobs`）**，跨三庫遷移 | 已交付（`v0.12.0`） |
| **WebAuthn / Passkeys 防釣魚認證與 SCIM 2.0 企業目錄同步（`modules/identity/webauthn` + `modules/scim`）** | 補齊核心已預留接縫之兩大企業級身分標準：<br>1. **WebAuthn / Passkeys（`modules/identity/webauthn`）**：對接 `security/identity` `"webauthn"` 認證／MFA 契約與 `modules/oidcserver`，支援硬體安全金鑰（YubiKey）與平台生物辨識（TouchID／Windows Hello）防釣魚無密碼登入與 AAL3 高強度二階段驗證（Challenge 經 `platform/cache.EphemeralStore` 單次原子消耗、相容同步型 Passkey `SignCount = 0` 之複製偵測與跨三庫憑證存放）<br>2. **SCIM 2.0 企業目錄同步（`modules/scim`）**：提供 RFC 7643／7644 `/scim/v2/Users` 與 `/scim/v2/Groups` 入站佈建端點（相容 Entra ID／Okta `PATCH` 語法差異），透過 `v0.8.0` `policy.SyncOriginRoles`（`Origin = "scim:<provider>"`）精確對帳群組角色，並於員工離職／停用時**同交易即時撤銷全部有效 Session、Refresh Token 家族與名下委派憑證**。詳見 [v0.12 規劃書 §4、§6](design/panGOlin-framework_v0.12%20決策規則引擎與高階企業身分規劃書.md#s-4) | **核心 SCIM 2.0 與 WebAuthn CBOR／COSE 驗簽 100% 自建（純 stdlib）**，零新增根依賴，跨三庫遷移 | 已交付（`v0.12.0`） |
| **可重排組態 Builder、多來源 Secrets 與純 Go OS Keyring（`kernel/config` + `kernel/config/oskeyring` + `pangolin secrets`）** | 1. 保留 `NewLoader` 並擴充為五層（`defaults < file < secrets < environment < cli`）；新增 ASP.NET Core 風格可重排 `config.Builder`（last-in wins）、`ParseJSONMap`、`KeyPerFileProvider`（`os.OpenRoot`），並接通 `kernel/runtime` 與 `kernel/app`<br>2. 新增多來源 Secrets Port（`SecretStore`／`MutableSecretStore`／`ListableSecretStore`）、`ParseSecretMapJSON` 與 5 個純 stdlib 實作（`MapStore`、`ChainStore`、`RouterStore`、`DirStore`、`UserSecretsStore`）<br>3. 新增純 Go 零 CGO `kernel/config/oskeyring`（Windows `advapi32.dll` 2560B 上限、macOS `security -i` stdin `-X`、Linux `secret-tool`）與 `pangolin secrets` CLI（禁止 argv 傳明文密鑰） | **100% 自建（純 stdlib）**，零新增依賴／零 CGO | 已實作（`0.12.0-dev`） |
| **外部與動態權限授權體系（`security/scope/external` + `RoleTemplateStore` + `modules/externalcred` + `modules/decisions/policy`）** | 1. `security/policy` 動態貢獻 SPI（`RoleResolver`／`RuleEvaluator`／`BatchRuleEvaluator`）與跨三庫 `RoleTemplateStore`（`4980001_policy_role_templates.sql`，`單一實例 > 租戶模板 > 系統模板` 覆寫與 `tplver`/`systplver` Epoch 快取）<br>2. `security/scope/external`（Mode C 外部權威 `ScopeProvider`，零 DB tx 耦合、HMAC 快照、`FreshnessWithinWindow`、交易內僅使用已驗證快照、`singleflight`、L2 `MaxStale=0`、`CustomAuthorizeEscapeHatch` 強制兜底）<br>3. `tools/archguard.CheckAuthzDesign` 非阻斷 `[ADVISORY]` 診斷與 CLI `--preset scope --authority external`<br>4. 純標準庫 `modules/externalcred`（`4980002_externalcred.sql`、`4980003_oauth_generations.sql`，無 `id_token` S256 PKCE + 機器憑證、`singleflight` + `platform/lock` 刷新、`RevokeAccountTokensHook`）與 `modules/decisions/policy` CEL 橋接（`Undetermined` fail-closed、`RestrictOnly`）。詳見 [ADR28](docs/adr/ADR28-dynamic-external-authorization.md) | **100% 自建（純 stdlib）**，零新增依賴／零 CGO，跨三庫遷移 `4980001`–`4980002` | 已實作（`0.12.0-dev`） |

---

## `v1.0.0` — 公開契約穩定版（目標發布：2027/01）

- **公開契約全面凍結**：正式凍結核心公開 Port（`kernel/*`、`domain`、`application`、`persistence/*`、`transport/http`、`security/*`、`tenancy`、`events/*`、`platform/*`、`pangolintest`）、Module 生命週期、CLI／`pangolin check` 護欄契約與分散式事件 Wire Contract，進入嚴格 SemVer 2.0 相容性承諾。
- **官方文件 `1.0` 全站重整與 `0.x` 預覽快照退場**：重整三語系（`zh-Hant` / `en` / `ja-JP`）文件資訊架構並移除正文中過渡性的 `New in v0.x` 標記與版本流水帳；將 Docusaurus 網站內累積的 `0.x` 歷史快照歸檔退場，以乾淨的 `v1.0.0` 作為官方文件站首個正式基線（Git 倉庫內 `docs/release-notes/`、`docs/evidence/` 與歷史 Git Tags 完整保留，並先解耦 `check_release_versions.py` 歷史版號檢查來源，見 [v0.10 規劃書 §6.2、§8](design/panGOlin-framework_v0.10%20AI%20鐵籠護欄及測試工具箱與網路邊界規劃書.md#s-6)）；自 `1.0` 起文件快照改採 **`Major.Minor` 世代切版制**（Patch 修錯原位更新不另切快照）。
- **累積品質與防回歸總驗收**：通過全倉七維度測試品質門檻（T1 全倉覆蓋率 ≥ 92%／全框架套件逐一 ≥ 90%、T2 `Fuzz*`、T3 對抗式安全負向測試、T4 屏障併發／`-race`／故障注入、T5 真實三庫整合測試、T6 契約／ArchGuard／文件範例編譯／E2E／災難復原演練、T7 `Benchmark*`）。
- **升級與長期維護治理**：發布完整 `v0.x`→`v1.0.0` 跨版本升級遷移指南、棄用退場政策、安全通報與長期維護（LTS）支援承諾。

---

## 後續項目（`v1.x` 選配生態與版本未定項目）

以下項目皆建構於 `v1.0.0` 已凍結的公開 Port 與版本化管理 API 之上，可作為獨立倉庫或獨立可選 Go sub-module 按需交付，不破壞核心相容性亦不阻塞 `v1.0.0` 發版：

### pangolin-ui 管理後台

**Planned。** OIDC Server 提供版本化管理 API。登入、MFA、同意和登出透過 Headless API 續行。管理後台 UI 另行排程，首版建置、安裝及驗收均不依賴前端資產。

- **功能範圍**涵蓋 OIDC 總覽、Client 與密鑰、Scope／Audience、Claims、同意與授權、Session、Issuer／公鑰及稽核，並可同步納入租戶生命週期（`modules/tenantmanagement`）、權限／設定／方案及 Outbox／Inbox／Jobs 死信重送與排程運維管理頁面。Vue 3 專案可容納其他模組的管理頁面。
- **整合方式**採獨立 Git 倉庫與版本，不使用 Git Submodule。管理後台由獨立專案消費版本化管理 API。框架不註冊 UI 契約或掛載前端資產。
- **交付驗收**涵蓋跨倉庫 CI、Release 成品校驗、UI 端 `go:embed` 封裝、乾淨環境 `go get` 安裝及內建與替換後台的瀏覽器測試。

詳細設計見 [OIDC Server 模組規劃書](design/panGOlin-framework_OIDC%20Server%20模組規劃書.md) §4.2–§4.3、§8。[本機驗證紀錄](docs/evidence/oidcserver-feasibility.md)保留原型結果，目標倉庫的 Actions 與 Release 流程待建庫後驗證。

### 外部雲端 KMS / Vault 金鑰供應器子模組（`security/keyring/kms`、`security/keyring/vault`）

**Planned（選配獨立 Go sub-module，契約邊界見 [v0.11 規劃書 §8.3](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-8)）。** 實作核心已凍結之 `security/keyring.EnvelopeEncryptor` Port，提供 AWS KMS、GCP Cloud KMS、Azure Key Vault 與 HashiCorp Vault 根金鑰封裝（KEK 包覆本機／DB DEK）子模組，滿足金融與受監管產業「主金鑰永不落地應用伺服器與資料庫」之合規要求，同時將重型雲端 SDK 完全隔離於根 `go.mod` 之外。

### 微服務內部 gRPC 傳輸與額外訊息匯流排子模組（`transport/grpc`、`events/kafka`、`events/redis`）

**Planned（選配獨立 Go sub-module，契約邊界見 [v0.11 規劃書 §8.3](design/panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md#s-8)）。** 針對從模組化單體按領域拆分為多服務部署的大型團隊：
- **`transport/grpc`**：提供自動傳遞與驗證 W3C `traceparent`、`transport/http/propagation` 簽章身分／Tenant／Scope／分享憑證、剩餘 Deadline 預算與標準錯誤碼映射之 Unary／Stream Interceptor。
- **`events/kafka` 與 `events/redis`**：實作既有 `events/outbox`／`events/inbox` Broker 傳輸 Port，供已標準化採用 Apache Kafka 或 Redis Streams 的企業環境免額外維運 NATS 即可接入可靠事件匯流排。

### ONNX 機器學習決策提供者（`modules/decisions/onnx`）

**Planned（選配獨立 CGO 子模組，契約邊界見 [v0.12 規劃書 §5](design/panGOlin-framework_v0.12%20決策規則引擎與高階企業身分規劃書.md#s-5)）。** 為外部訓練匯出之 ONNX 決策樹／樹集成與迴歸模型（`ai.onnx.ml.TreeEnsemble`）提供行程內 `modules/decisions` 提供者（支援單筆與 `[N, 特徵]` 批次推論、分類機率信心度映射、`platform/settings` 多租戶模型版本切換與啟動期 DTO／模型 Shape 對照檢查）。因 Go 綁定 ONNX Runtime 需依賴 CGO 與各作業系統原生動態庫（`libonnxruntime`），一律隔離於獨立可選 Go sub-module，確保核心與純 Go 模組維持 100% 零 CGO 單一靜態執行檔體驗。
