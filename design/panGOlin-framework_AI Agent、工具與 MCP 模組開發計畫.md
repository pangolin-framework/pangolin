# panGOlin-framework｜AI Agent、工具與 MCP 模組開發計畫

讓 panGOlin 開發者用一份 **Operation-First 的具型別操作定義**，安全地向外投影給 HTTP Endpoint、內部 AI Agent 與雙向 MCP。應用可單獨採用結構化決策（零 DB 遷移）、單獨部署多組織 MCP Server／Client（零 LLM SDK 依賴），或完整組裝具備核准暫停／恢復、撤權安全壓縮與多組織 Workspace 政策繼承的 AI Agent 平台。

> **狀態**：`Planned`（重擬版 v2）  
> **對照基線**：[VERSION](../VERSION) `0.9.0-dev`，提交 `072132e`（已納入 [ADR24 Middleware 與 Options](../docs/adr/ADR24-middleware-and-options.md) 及 [ADR25 MVC、Pages 與模組 Web 資源](../docs/adr/ADR25-mvc-pages-web-resources.md)）  
> **契約界線**：本文中所有新增套件、介面、Go API、資料表、遷移檔名、`AI-001`–`AI-012` 與 `INV-AI-001`–`INV-AI-006` 均為**擬議契約**，尚未交付或指定發行版。現行系統行為一律以 `072132e` 原始碼與既有測試證據為準；既有實測基線與未驗證缺口見 [§11](#s-11)。

---

## 0. 舊版計畫（`f0f1dba`）問題清查與重擬依據

舊版計畫書停留在 `f0f1dba`（比現行 `develop` 落後 25 個 commit），並有多處與框架實碼矛盾、責任倒置或違反單向依賴的缺陷。以下為逐檔查核原始碼後確認的 **10 項核心問題** 與重擬版修正方向：

| # | 舊版問題 | 實碼查證依據（`072132e`） | 新版修正方向 |
|---|---|---|---|
| 1 | **基線落後 25 個 commit，漏接 ADR24 與 ADR25** | 舊版未涵蓋 [`kernel/options/options.go`](../kernel/options/options.go)（`StartRoot` 在 `readerWithDefaults` 後、`comp.seal` 前的物化與深拷貝封存）、[`kernel/runtime/root.go`](../kernel/runtime/root.go)（`StartRootWithVisitor`）、[`kernel/app/app.go`](../kernel/app/app.go)（`WithRootVisitor`）、[`transport/http/application.go`](../transport/http/application.go)（`Build`／`BuildAround`）、[`transport/http/bind.go`](../transport/http/bind.go)（`BindService`／`BindHandler`）、ADR24 §7 協定端點安全標頭隔離，以及 [`internal/scaffold/assets/common/internal/app/app.go.tmpl`](../internal/scaffold/assets/common/internal/app/app.go.tmpl) 的 Ready 視窗封口。 | 以 `072132e` 為唯一基線；全套 AI／MCP 模組採用 `kernel/options.Add[T]` 與 `transport/http.Application` 組裝，明定協定與串流端點留在通用 `SecurityHeaders` 鏈外，並對齊 `StartRoot` → `options` 物化 → `DI Seal` → `RootVisitor` → `Start` → `Ready` → `Serve` 完整生命週期。 |
| 2 | **工具註冊方向顛倒（Transport-First + 拆解私有 `EndpointOption`）** | [`transport/http/endpoints.go`](../transport/http/endpoints.go) 中 `endpointOptions` 為未匯出 struct，`EndpointOption` 是閉包；`Endpoints` 必開根 UOW（與自管 UOW 或 `AuthzTimingBeforeUOW` Service 衝突）；`WithResourcePolicy[Req]` 依賴 HTTP Body 泛型（`QueryEndpoint` 無 `Req`）；`WithResourceCheck` 綁 `*http.Request`；`WithIdempotencyHeader` 僅抽出 `Input[Req].IdempotencyKey`；舊版讓 `toolhttp` 吃 `...web.EndpointOption` 並要求修改 `transport/http` 曝露私有投影，且讓 HTTP Handler 依賴 `*aitools.Registry`。 | 改採 **Operation-First 單一定義向外投影**（`aitools.QueryDef[In, Out]`／`CommandDef[In, Out]`），由 `toolhttp` 單向呼叫公開的 `transport/http` 既有工廠。**核心 `transport/http/endpoints.go` 零改動**，HTTP 端點不反向依賴工具目錄或 Agent。 |
| 3 | **`modules/oidcserver/mcp.go` 與 `security/identity` 委派機制不相容** | [`modules/oidcserver/mcp.go`](../modules/oidcserver/mcp.go) 的 `verifyMCP` 只回傳 `go-sdk/auth.TokenInfo`（未安裝 `security/identity`、`tenancy` 或 `scope`），且 `Extra` 僅含 `tenant`、`client_id`、`owner`，缺少 `grant_id`。同時 [`security/identity/identity.go`](../security/identity/identity.go) 與 [`security/identity/pipeline.go`](../security/identity/pipeline.go) 將 `KeyDelegation` 鎖死於 `APIKeyKind` + `MethodAPIKey` + 單一固定 `ScopeRef`。 | **不更動既有 `KeyDelegation` 語意**。在 `modules/oidcserver/mcp.go` 做最小加法於 `Extra` 補曝露 `"grant_id": claims.Grant` 並提供唯讀 grant 存活性查核契約；由 `modules/mcp` 的 `TokenBridge` 透過可信 `identity.Verifier` 接入 `identity.Pipeline`，再以 package-private `ambient.Var[OAuthDelegation]` 搭配 `policy.Authorizer` 裝飾器強制 OAuth `scopes` 天花板與固定 `owner` 鎖定。 |
| 4 | **多組織 MCP 目標選擇與 `ProtectMCP` 單一路徑矛盾** | [`modules/oidcserver/mcp.go`](../modules/oidcserver/mcp.go) 強制 `r.URL.Path != u.Path && r.URL.Path != meta` 交回 OP 處理，只支援單一精確路徑（無法掛載 `/mcp/orgs/{id}`），且標準 IDE MCP Client 無法逐次更換 HTTP Header。 | 明定三種 MCP Scope 模式，其中**啟用組織模組時以 `ScopeModeMultiOrg` 為標準預設**（純租戶為 `ScopeModeTenantOnly`，`ScopeModeFixedOwner` 僅供專用鎖定 Client）；單一 MCP 安裝即可承載使用者在 1 個或多個組織的不同權限而無須重裝。透過可驗證 `ScopeSelector`（HTTP Header、MCP `_meta` 或在 `ScopeModeMultiOrg` 預設啟用、驗證綁定後即剝離的參數信封）與租戶 Scope 自動綁定的組織探索工具接入模式（核心不依賴 `modules/organization`），禁止靜默猜測組織，多來源衝突一律 `SCOPE_HINT_CONFLICT`。 |
| 5 | **核准儲存責任倒置與 `statemachine.Fire` 交易陷阱** | 舊版要應用自寫併發難度最高的 `ApprovalStore`，卻由框架宣告 `INV-AI-002` 與三庫 `FORCE RLS` 責任；同時 [`platform/statemachine/statemachine.go`](../platform/statemachine/statemachine.go) 的 `Runner.Fire` 強制要求活動中的 `ReadWrite` Transactional UOW（呼叫 `uow.Check(ctx, true)` 且 `activeUOW.Options().Transactional` 為真），不能直接套用於記憶體或非交易儲存。 | 框架交付中立 `ApprovalStore` Port + 記憶體參考實作（僅測試／單節點不可恢復）+ **官方三庫（PostgreSQL／MySQL／SQLite）`modules/aitools/database` Adapter 與遷移 `4950001`**；**只有核准 UI 歸應用或 `pangolin-ui`**。核准狀態轉移改為純 Domain 狀態轉換函式，由 Application 在 `ReadWrite` Transactional UOW 內執行 `expectedRevision` + `claim_token` CAS 持久化。 |
| 6 | **`platform/settings` Locked 優先序反轉與動態工具鍵爆炸** | [`platform/settings/management.go`](../platform/settings/management.go) 與 [`platform/settings/configuration.go`](../platform/settings/configuration.go) 中，被 `WithLockedConfiguration` 鎖定的 `Config` 層會**跳至最高優先序**覆蓋所有可變層；舊版把 `Workspace` 擺在最高層會繞過鎖定。且 `settings.Service` 要求建構期靜態宣告所有 `Definition` key，無法容納動態外部 MCP 工具，也會在每輪產生 `2N` 次逐鍵查詢。 | 明確分工：`platform/settings` 只承載粗粒度全域／Scope AI 開關（並明確先檢查 `IsLocked`，鎖定鍵不可被 Workspace 或任何可變層覆寫）；逐工具覆寫（含靜態與動態外部 MCP 工具）改走專用批次可讀 `ToolPolicyStore`，複用可信 [`settings.Ancestry`](../platform/settings/settings.go) 繼承鏈。 |
| 7 | **過度綁定 OpenAI 專屬 Responses API 壓縮契約** | 舊版把供應商專屬不透明壓縮項目直接放入第 1 節核心需求，未建立供應商中立的 Model IR、嚴格 JSON Schema 編譯規則（ADR22 Value Object／nullable／`time.Time`），也沒有撤權或換模型時的上下文失效降級模型。 | `modules/ai` 完全供應商中立，`Compactor` 為選配能力介面。`ConversationStore` 保存中立可讀歷史真源，`ProviderContextStore` 獨立保存綁定 `(Provider, Model, AuthRevision, PolicyVersion, ContextRevision)` 的可失效快照；任一條件異動即作廢快照，僅由仍有權讀取的中立歷史重建。 |
| 8 | **遺漏既有實碼關鍵契約（冪等授權、SSRF、`WriteTimeout`、stdio 隔離）** | (a) [`persistence/idempotency/store.go`](../persistence/idempotency/store.go) 的 `identity()` 會把 `IdempotencyOp` 原樣交給 `s.authorize(ctx, operation)`，未映射工具 Permission 會直接被拒；(b) [`modules/webhook/webhook.go`](../modules/webhook/webhook.go) 已有 dial-time `IsBlockedIP` 與禁重導護欄，舊版未對齊；(c) [`internal/scaffold/assets/common/internal/app/app.go.tmpl`](../internal/scaffold/assets/common/internal/app/app.go.tmpl) 預設 `WriteTimeout: 6 * time.Second`，會腰斬 Streamable HTTP SSE 與 Agent 串流；(d) 舊版未規範 stdio 的 `stdout` 獨占、環境變數白名單與跨平台程序群組回收。 | 逐項補齊強制契約：冪等 `IdempotencyOp` ↔ Permission 映射與正規化 JSON `Fingerprint`；外部 MCP HTTP Client 對齊 dial-time SSRF 與禁憑證重導；串流端點使用 `http.ResponseController` 管理寫入期限；stdio 強制日誌導向 `stderr`、執行檔／環境白名單與 Windows／Unix 程序樹回收。 |
| 9 | **治理機制與子模組登錄對接錯誤** | [`scripts/release_manifest.py`](../scripts/release_manifest.py) 鎖死既有核心 104 需求／602 子測；[`tests/quality/invariants.json`](../tests/quality/invariants.json) 為實際機器檢核 JSON 登錄檔（非工程品質規範 §3.3 示意 YAML）；[`tests/quality/standard.json`](../tests/quality/standard.json) `optional_submodules` 與 [`scripts/usecase_evidence.py`](../scripts/usecase_evidence.py) `OPTIONAL` 須同步；[`scripts/check_release_versions.py`](../scripts/check_release_versions.py) 與 [`tools/archguard/archguard_test.go`](../tools/archguard/archguard_test.go) 會動態掃描全部巢狀 `go.mod` 與時鐘紀律。 | 收斂為 **2 個選配 Go 子模組**（`modules/ai/openai`、`modules/mcp`），比照 §18 OIDC Server 以增量章節（擬增列實作規範 §19 與里程碑規劃書附節）納管，不更動核心 104／602 鎖定範圍，並明確列出所有須同步的治理清單。 |
| 10 | **缺乏分期 MVP 切線與前期技術 Spike 門檻** | 舊版沒有具體 Go 型別簽名、資料表／遷移號規劃與可驗證的技術 Spike 門檻，一次堆疊工具、核准、MCP、OpenAI、Agent 與 Workspace 風險過高。 | 改採 **Stage 0 Spike → Stage 1–4 漸進交付**，每階段均具備獨立編譯價值與明確 Exit Gate；在進入高風險整合前先以最小隔離實驗證實 SDK 契約與邊界。 |

---

<a id="s-1"></a>

## 1. 交付邊界、四種獨立組裝與核心情境

### 1.1 四種獨立組裝矩陣（Profiles）

所有 AI／工具／MCP／Agent／Workspace 能力皆為純選配；框架絕不預載特定應用的業務工具，也不在未安裝時對既有部署增加任何依賴、設定、遷移或背景工作。

| 組裝模式 | 引入套件 | 額外第三方執行期依賴 | 必要 DB 遷移 | 獨立可用能力 |
|---|---|---|---|---|
| **1. 純框架（Zero AI）** | 既有核心模組 | 無（根 `go.mod` 零新增） | 無 | 既有 JWT、OIDC、HTTP、MVC／Pages、UOW 與三庫部署 100% 不變 |
| **2. 僅 AI 結構化決策** | `modules/ai`（+ 選配子模組 `modules/ai/openai`） | 僅子模組引入 OpenAI Go SDK | 無 | `NewDecisionSchema[T]` + `ai.Decide[T]` 型別安全結構化決策、串流與選配壓縮 |
| **3. 僅工具與企業級 MCP** | `modules/aitools`（+ 選配 `toolhttp`、`database`）+ 子模組 `modules/mcp` | 僅子模組引入 MCP Go SDK（對齊 `modules/oidcserver`） | 若啟用核准持久化：`4950001` | Operation-First 工具目錄、雙投影 HTTP、多組織 MCP Server（可接 `oidcserver.ProtectMCP`）、外部 MCP Client 與核准流程 |
| **4. 完整多組織 AI Agent 平台** | 模式 2 + 3 + `modules/aiagent`（+ 選配 `database`、`http`、`modules/aiworkspace`） | 同上（根 `go.mod` 零新增） | `4950001` + `4950002`（+ 選配 `4950003`） | 多輪工具呼叫、SSE 串流、核准暫停／恢復、撤權安全壓縮與多組織 Workspace 政策繼承 |

### 1.2 必須滿足的核心業務情境

- **單一操作定義多入口複用**：業務開發者宣告一次型別化 Query／Command 操作定義，同時提供 HTTP JSON API、內部 Agent 工具與外部 MCP 工具，權限、驗證、資源政策與交易邊界完全一致。
- **多組織 MCP 單一登入存取**：一位使用者在 MCP Client 只會安裝**一個** MCP Server、登入**一次**，無法也不應為不同組織或不同權限（如組織 A Admin、組織 B Viewer）各裝一套 MCP。只要系統啟用組織模組，即使使用者目前僅屬單一組織，單一安裝從第一天即採多組織就緒契約；未來新增／移除組織或調整任一組織角色時，無須重裝或重登即可自動反映最新系統權限。每次呼叫仍限定單一 `ScopeRef`，逐次重驗成員資格、Permission 與資源歸屬。
- **A/B 多組織隔離範例**：同一位使用者在組織 A 具寫入權、在組織 B 僅具讀取權。在 A 發起寫入並等待核准期間切換至 B：畫面標示目前位於 B 且僅顯示 B 的歷史；A 的延遲串流或壓縮結果只能回到 A，絕不顯示或寫入 B；在 B 嘗試寫入直接拒絕；切回 A 後，若使用者已遭撤權，即使先前核准已通過仍阻止執行。
- **核准與風險控制**：查詢預設自動執行，寫入預設需人工核准；只有應用在程式碼定義明示 `AllowAutoApprove: true` 的低風險寫入，才可依有效政策放行自動執行。**框架交付核准狀態機與官方三庫 `ApprovalStore`，應用（或 `pangolin-ui`）僅負責核准 UI。**
- **嚴格 Scope 與純租戶相容**：支援 `tenant-only` 與 `organization-enabled`；對話、壓縮視窗、Run、工具呼叫與核准紀錄均按完整 `ScopeRef` 與主體隔離。

---

<a id="s-2"></a>

## 2. 套件拓撲、依賴方向與 Root DI／Options／Lifecycle 裝配

### 2.1 套件歸屬與子模組收斂

相較於現行根 [`go.mod`](../go.mod) 零新第三方依賴原則，本次僅新增 **2 個選配可發布 Go 子模組**（比照 `persistence/bob`、`persistence/ent`、`modules/identity/oidc`、`modules/oidcserver`、`platform/blob/s3`、`platform/cache/redis`）：

| 位置（擬議） | 模組形態 | 公開責任 | 強制依賴限制 |
|---|---|---|---|
| `modules/ai` | 根模組（零新依賴） | 模型能力介面（`Generator`、`Streamer`、`StructuredGenerator`、`Compactor`）、中立 IR、`NewDecisionSchema[T]`、`Decide[T]` | 不匯入任何 AI SDK、`aitools`、`aiagent`、`aiworkspace`、`mcp`、`transport/http` 或具體 DB driver |
| `modules/ai/openai` | **選配 Go 子模組** | OpenAI Responses API Adapter、嚴格 Schema 轉換、自動門檻與顯式 `Compact` | SDK 型別完全封裝於 Adapter 內部；不反向匯入 `aitools`、`aiagent`、`mcp` |
| `modules/aitools` | 根模組（零新依賴） | Operation-First 工具定義（`QueryDef`／`CommandDef`）、封存目錄、呼叫管線、純 Domain 核准狀態機、`ApprovalStore`／`ToolPolicyStore`／`ResultReconciler` 中立 Port | 僅依賴 `kernel/*`、`application`、`security/*`、`platform/audit`、`persistence/uow`、`persistence/idempotency`（中立介面）；不匯入 `transport/http`、`ai`、`aiagent`、`mcp` 或具體 DB driver |
| `modules/aitools/schema` | 根模組子套件（零新依賴） | 嚴格 JSON 解碼（對齊 `transport/http/endpoints.go`）、Go Struct → JSON Schema 編譯（MCP 投影／LLM Strict 投影）、ADR22 Value Object `JSONSchemaProvider` | 不匯入 `transport/http`、`modules/ai`、`modules/mcp` |
| `modules/aitools/toolhttp` | 根模組橋接套件 | 單向將 `aitools.QueryDef`／`CommandDef` 投影為 `transport/http` `http.Handler` | 唯一同時匯入 `modules/aitools` 與 `transport/http` 的橋接套件；**`transport/http` 絕不反向匯入** |
| `modules/aitools/database` | 根模組三庫 Adapter | 官方 `ApprovalStore` 三庫實作（PG／MySQL／SQLite）與遷移 `4950001_aitools_approvals.sql` | 透過 `persistence/database` 方言中立介面實作；支援 `database.Current(ctx)` 與 PG `FORCE RLS` |
| `modules/mcp` | **選配 Go 子模組** | 雙向 MCP Server／Client（Streamable HTTP + stdio）、`TokenBridge`（OIDC ↔ `identity.Pipeline`）、`ScopeSelector`、SSRF 與 stdio 隔離、外部 `ToolSource` 轉接 | 對齊 [`modules/oidcserver/go.mod`](../modules/oidcserver/go.mod) 的 `github.com/modelcontextprotocol/go-sdk v1.9.1` 避免 MVS 衝突；不硬依賴 `modules/oidcserver`、`modules/organization` 或 `modules/aiagent` |
| `modules/aiagent` | 根模組（零新依賴） | 多輪 Agent 執行器、`ConversationStore`／`RunStore`／`ProviderContextStore` Port、撤權失效判定、有界 `EventSink` 串流、選配工具執行與恢復 | 依賴 `modules/ai` 與選配中立 `modules/aitools` Port；純對話模式免工具 Provider；不匯入任何 SDK 或 `transport/http` |
| `modules/aiagent/database` | 根模組三庫 Adapter | 官方對話／Run／工具呼叫／供應商上下文三庫實作與遷移 `4950002_aiagent.sql` | Entity-First、`database.Current(ctx)`、PG `FORCE RLS` |
| `modules/aiagent/http` | 根模組橋接套件 | Agent SSE 串流與恢復 HTTP 端點（使用 `transport/http.Application` 與 `http.ResponseController`） | 僅橋接 `modules/aiagent` 與 `transport/http` |
| `modules/aiworkspace` | 根模組（零新依賴） | 不可變 `Template`、租戶／組織 `Workspace` 實例、外部 MCP 連線設定（僅存密鑰參照）、批次政策覆寫與有效政策解析器 | 選配；複用 `platform/settings.Ancestry`；不讓 `aitools` 或 `aiagent` 查其私有表 |
| `modules/aiworkspace/database` | 根模組三庫 Adapter | 官方 Workspace／ToolPolicy／MCPConnection 三庫實作與遷移 `4950003_aiworkspace.sql` | Entity-First、`database.Current(ctx)`、PG `FORCE RLS` |

### 2.2 單向依賴拓撲

```mermaid
flowchart LR
  subgraph Core["框架既有核心（零反向依賴）"]
    K["kernel/* (options, runtime, ambient, clock)"]
    APP["application / persistence/* / security/* / platform/*"]
    HTTP["transport/http (Application, Endpoints)"]
  end

  subgraph RootAI["新增根模組套件（零新第三方依賴）"]
    AI["modules/ai"]
    TOOLS["modules/aitools (+ schema)"]
    THTTP["modules/aitools/toolhttp"]
    TDB["modules/aitools/database"]
    AGENT["modules/aiagent"]
    AHTTP["modules/aiagent/http"]
    ADB["modules/aiagent/database"]
    WS["modules/aiworkspace"]
    WDB["modules/aiworkspace/database"]
  end

  subgraph SubMods["選配 Go 子模組（隔離外部 SDK）"]
    OPENAI["modules/ai/openai"]
    MCP["modules/mcp"]
  end

  AI --> K
  TOOLS --> K
  TOOLS --> APP
  THTTP --> TOOLS
  THTTP --> HTTP
  TDB --> TOOLS
  TDB --> APP
  OPENAI --> AI
  MCP --> TOOLS
  MCP --> K
  MCP --> APP
  AGENT --> AI
  AGENT --> TOOLS
  AHTTP --> AGENT
  AHTTP --> HTTP
  ADB --> AGENT
  ADB --> APP
  WS --> TOOLS
  WS --> APP
  WDB --> WS
  WDB --> APP
```

> **ArchGuard 邊界**：必須擴充 [`tools/archguard/imports.go`](../tools/archguard/imports.go) 強制檢查：`modules/ai`、`modules/aitools`、`modules/aiagent`、`modules/aiworkspace` 不得匯入 `openai-go` 或 `modelcontextprotocol/go-sdk`；非橋接套件不得匯入 `transport/http`；既有核心套件絕不匯入任何 `modules/ai*` 或 `modules/mcp`。此外，需在 `modules/ai`、`modules/aitools`、`modules/aiagent`、`modules/aiworkspace` 與 2 個巢狀子模組內遵循 `module.Base` / `ModuleMetadata()` 契約與 `clock` 紀律。

### 2.3 對齊 `072132e` 的 Root DI、`kernel/options` 與生命週期

使用 [`kernel/runtime.StartRoot`](../kernel/runtime/root.go)（或需單次走訪時使用 `StartRootWithVisitor`／[`app.WithRootVisitor`](../kernel/app/app.go)）。所有模組以具名 struct 指標提供，`DependsOn() []module.Ref` 使用非指標 `module.Of[T]()`，嵌入 `module.Base` 宣告穩定名稱、SemVer 與所需的 `RequiredScopeKinds`。

| 啟動／停機階段 | 框架現行機制（`072132e`） | AI／MCP／Workspace 模組責任 |
|---|---|---|
| `LoadRoot` | 閉環驗證 Type、版本約束、重名與循環 | 拒絕重複模組名、非法版本與未宣告相依；純 AI／純 MCP 組合不拉入多餘模組 |
| `PreConfigure` | 全模組屏障完成 | 註冊預設組態鍵（`b.SetDefault`），不解析服務、不連線外部端點 |
| `Configure` | 全模組屏障完成 | 以 `b.Services()` 註冊建構子與唯一契約 `Export`；**以 `kernel/options.Add[T]` 註冊各模組純值 `Settings`（必填 `Defaults`/`Bind`/`Validate`/`Clone`）**，錯誤透過 `options.NewFieldError` 分類而不外洩金鑰或設定原值 |
| `PostConfigure` | 全模組屏障完成 | 宿主明確 `Bind` 或帶理由 `ReplaceContract`（例如替換 `ApprovalStore`、`ToolPolicyStore`、模型 `Generator` 或 `ScopeSelector`） |
| `readerWithDefaults` → **`options` 物化** | `StartRoot` 在 `comp.seal` 前依優先序 `Defaults < Configure < SetDefault < defaults < file < environment < cli` 執行一次深拷貝封存 | 驗證 API 端點 URL、限額、逾時、SSRF 白名單、stdio 執行檔白名單與正有限值；非法組態立即啟動失敗 |
| `DI Seal` | 驗證 missing／ambiguity／captive dependency／visibility | 確保 Singleton 不捕獲 Operation Scope 服務，確保無跨模組未授權私有依賴 |
| `RootVisitor`（可選） | Seal 後、`StartupChecks` 前單次拓撲走訪 | 宿主若結合 ADR25 嵌入式 Web 管理資源或 UI 覆寫（如 `pangolin-ui`），在此單次收集公開／模板 Overlay，不重跑 `LoadRoot` |
| `StartupChecks` & `RequiredScopeKinds` | 驗證 schema 相容性、PG app role 與 Scope Kind | 啟用 DB Adapter 時檢查 `4950001`–`4950003` 遷移相容性與 `FORCE RLS`；檢查所需 `ScopeKind` 已有唯一 Provider |
| `Start`（拓撲序） | 取得逐模組受限 `module.Runtime` | 唯一目錄擁有者收齊所有工具定義、驗證重名／Permission／Schema 並封存 `Catalog`；捕獲自身 `rt.OpenScope` 作為受限工廠函式供 Operation 解析（**禁止傳出容器或長期保留 Operation 服務**）；以 [`runtime.RegisterParticipant`](../kernel/runtime/participant.go) 登記背景 worker／MCP stdio 子程序／串流管理器的 drain participant |
| `Ready` → 開始 `Serve` | 參照 [`internal/scaffold/assets/common/internal/app/app.go.tmpl`](../internal/scaffold/assets/common/internal/app/app.go.tmpl) 視窗封口 | `Start` 僅做 `net.Listen` 綁定，全部模組 `Start` 完成並標記 `Ready` 後才呼叫 `server.Serve(listener)`，杜絕 Ready 前接入工具或 MCP 請求 |
| 停機 | 撤 Ready → `Quiesce` → `Drain` → 逾時則 `Cancel` → 反序 `Stop` → DI Cleanup | 停止接入新工具與 Run 認領；限時 Drain 進行中的工具／SSE；等待核准的操作僅持久化為 `WaitingForApproval`，**絕不阻塞 Drain**；關閉 MCP stdio 子程序群組；DI Cleanup 擁有的資源不得於 `Stop` 重複關閉 |

> **Operation Scope 邊界**：DI `Operation` Scope 管理物件存活期，`scope.ScopeRef` 決定資料 owner，`uow.Scope` 決定交易邊界。三者嚴格分離；每次操作結束時以有界 `context.WithoutCancel(ctx)` 呼叫 `opScope.Close(cleanupCtx)`，並保留主要錯誤與清理原因。

---

<a id="s-3"></a>

## 3. Operation-First 工具契約、嚴格 Schema 與 `toolhttp` 零改核心投影

### 3.1 單一定義向外投影（取代舊版 `toolhttp.AsTool` + 拆解 `EndpointOption`）

舊版要求修改 [`transport/http/endpoints.go`](../transport/http/endpoints.go) 曝露私有選項，並讓 HTTP 端點反向依賴 `*aitools.Registry`。新版反轉為 **Operation-First**：由宿主組裝層（或業務組裝模組）以具型別結構宣告操作契約一次，同一份定義可分別：
- 註冊進 `*aitools.Registry`（供內部 Agent 與外部 MCP Server 選用），以及
- 透過 `toolhttp` 單向投影為標準 `http.Handler`（內部直接呼叫既有的 `transport/http.QueryEndpoint`／`CommandEndpoint`，**核心 `transport/http` 零修改**）。

以下為**擬議 Go API 示意**（尚非現版可編譯介面）：

```go
// SearchInput 與 SearchResult 為業務模組公開 DTO（可實作 Validate() error）。
type SearchInput struct {
    Keyword string `json:"keyword" jsonschema:"required,minLength=1,maxLength=128"`
    Limit   int    `json:"limit,omitempty" jsonschema:"minimum=1,maximum=100"`
}

func (in SearchInput) Validate() error { /* 業務格式檢查 */ return nil }

// ProductQueries 為業務模組 Export 的 Application Port。
type ProductQueries interface {
    Search(context.Context, SearchInput) (SearchResult, error)
}

// 1. 宣告單一 Operation-First 定義（零 HTTP 依賴、零 SDK 依賴）。
searchDef := aitools.QueryDef[SearchInput, SearchResult]{
    Name:              "product.search",
    Version:           "1.0.0",
    Description:       "依關鍵字搜尋商品（限目前 Scope）",
    Permission:        "product.read",
    AllowedScopeKinds: []string{"tenant", "org.organization"},
    ExecutionMode:     aitools.ExecutionManaged, // 或 ExecutionSelfManaged
    RiskLevel:         aitools.RiskReadOnly,
    Exposure:          aitools.ExposeAgent | aitools.ExposeMCP,
    // HideWithoutScope: false, // 預設 false；僅工具名稱本身屬敏感管理面、須先綁定特定 Scope 才顯露時設 true
    Handler: aitools.ScopedQuery(openScope, ProductQueries.Search),
}

// 2. 註冊至工具目錄（供 Agent / MCP 使用）。
if err := aitools.RegisterQuery(reg, searchDef); err != nil {
    return err
}

// 3. 選配：單向投影為既有 transport/http Handler（不修改 transport/http/endpoints.go）。
//    decodeQuery 只負責從 URL query 綁定至同型別 SearchInput；HTTP 仍拒絕 Query body。
searchHTTP, err := toolhttp.QueryHandler(ep, searchDef, decodeSearchQuery,
    web.WithTimeout(5*time.Second),
)
```

寫入操作對應 `aitools.CommandDef[In, Out]`、`aitools.RegisterCommand` 與 `toolhttp.CommandHandler`：

```go
createOrderDef := aitools.CommandDef[CreateOrderInput, OrderDTO]{
    Name:              "order.create",
    Version:           "1.0.0",
    Description:       "建立訂單",
    Permission:        "order.create",
    IdempotencyOp:     "order.create", // 強制與 Permission 授權映射對齊（見 §4.3）
    ExecutionMode:     aitools.ExecutionManaged,
    RiskLevel:         aitools.RiskStandardWrite,
    AllowAutoApprove:  false, // 寫入預設必經人工核准，即使 Workspace 設 false 也拒絕放行
    Exposure:          aitools.ExposeAgent | aitools.ExposeMCP,
    ResourcePolicy:    checkOrderOwnership, // func(context.Context, CreateOrderInput) error
    Handler:           aitools.ScopedCommand(openScope, OrderCommands.Create),
}
```

### 3.2 HTTP 與工具入口語意對照

| 面向 | HTTP（經 `toolhttp` 投影） | Agent／MCP（經 `aitools.Executor`） |
|---|---|---|
| Query 輸入 | 沿用 `transport/http.QueryEndpoint`，**拒絕非空 body**，透過 `decodeQuery(ctx, web.QueryInput)` 綁定至 `In` 後呼叫 `In.Validate()` | 直接以嚴格 JSON 解碼為 `In` 並呼叫 `In.Validate()` |
| Command 輸入 | 沿用 `transport/http.CommandEndpoint`，嚴格解碼 `Input[In].Body`，讀取 `Idempotency-Key` 標頭 | 以嚴格 JSON 解碼為 `In`，冪等 key 由可信執行管線（`RunID`+`CallID` 或外部穩定操作識別）提供 |
| 入口檢查（`EntryCheck`） | 自動轉交 `web.WithEntry(def.EntryCheck)`，與 `web.WithPermission(def.Permission)` **並存皆須通過** | 呼叫前與交易內均須通過 `EntryCheck` 與 `Permission` |
| 資源檢查（`ResourcePolicy`） | 轉交 `web.WithResourcePolicy[In](def.ResourcePolicy)`（僅 Command）；Query 另以交易內呼叫 | 在已准入 UOW 內以本次解碼之 `In` 執行，禁止跨請求共用閉包狀態 |
| 傳輸差異 | 保留 `2xx`、`204`、RFC 9457 Problem Details 與 HTTP timeout | MCP 回傳協定結果或 `isError=true` 與安全代碼；**禁止構造假 `*http.Request` 或 HTTP loopback 回送** |

### 3.3 嚴格 JSON 解碼與 Schema 編譯契約（`modules/aitools/schema`）

獨立於 `transport/http`（零反向依賴），行為完全對齊 [`transport/http/endpoints.go`](../transport/http/endpoints.go)：

1. **嚴格解碼**：檢查有界位元組上限；拒絕空白輸入、`null` 頂層物件、未知欄位（`DisallowUnknownFields`）、重複鍵與 Unicode `SimpleFold` 大小寫折疊碰撞鍵、以及尾隨多餘 JSON token；最後呼叫 `Validate() error`。
2. **雙目標 Schema 投影**：啟動封存目錄時，一次從 Go 型別編譯並快取兩份 Schema：
   - **MCP JSON Schema**：標準 JSON Schema（2020-12），用於 `tools/list` 與輸出驗證。
   - **LLM Strict Schema**：滿足嚴格結構化輸出限制（`additionalProperties: false`、所有欄位列入 `required`、選填欄位以 `["T","null"]` 表示並於解碼層精確區分 omitted／explicit `null`／default）。
3. **ADR22 Value Object 與不支援型別**：
   - 支援標準 `time.Time`（RFC 3339 字串）。
   - 提供選配介面 `JSONSchemaProvider { JSONSchema() map[string]any }`，讓 ADR22 Value Object 或實作 `encoding.TextMarshaler`／`TextUnmarshaler` 的值物件明確宣告合法 Schema。
   - 啟動期**立即失敗並指出具體欄位路徑**：拒絕 `any`／`interface{}`、`map[string]any`、`chan`、`func`、未宣告上限的遞迴型別環、或未實作 `JSONSchemaProvider` 的不透明自訂解碼型別。

### 3.4 執行模式與交易責任矩陣

| 執行模式 | UOW／交易責任 | 授權時點 | 適用情境 |
|---|---|---|---|
| `ExecutionManaged`（預設） | `aitools` 呼叫 [`application.RunQuery`](../application/runner.go) / `RunCommand`（唯讀開 ReadOnly 確保 PG RLS；寫入必為 `ReadWrite` + `Transactional`） | 強制 `AuthzTimingBeforeAndInUOW`（入口快篩 + 交易內重驗 Permission + `ResourcePolicy[In]`，且早於冪等重播） | 一般新工具與標準 Application Service |
| `ExecutionSelfManaged` | `aitools` **不預開外層 UOW**；禁止於已有活動 UOW 中呼叫（否則 `UOW_BUSY`），由被呼叫 Use Case 自行管理 UOW／`AuthorizedCommandResult`／`AuthzTimingBeforeUOW` | 入口先驗身分、Scope、Permission、`EntryCheck` 與核准；Use Case 自行保證交易內再授權 | 既有自管交易與冪等的 Use Case |
| 外部 I/O（模型／外部 MCP／人審） | **一律在交易外執行**；狀態認領與結果落盤各自使用獨立短 UOW | 每次派送前重驗目的地、政策版本與身分 | 所有外部 LLM、MCP Client 與等待人工核准流程 |

> **註記**：`toolhttp` 在 `ExecutionSelfManaged` 模式下直接以獨立 `http.Handler` 包裝而不經會預開根 UOW 的 `Endpoints.CommandEndpoint`，避免雙重 UOW 或 `UOW_BUSY` 衝突。

---

<a id="s-4"></a>

## 4. 身分、OAuth 委派、多組織 Scope 與冪等授權對齊

### 4.1 OIDC MCP ↔ `security/identity` 委派橋接（不動既有 `KeyDelegation`）

實查顯示 [`security/identity/identity.go`](../security/identity/identity.go) 與 [`security/identity/pipeline.go`](../security/identity/pipeline.go) 將 `KeyDelegation` 嚴格限制給 `APIKeyKind` + `MethodAPIKey` + 單一固定 `ScopeRef`；而 [`modules/oidcserver/mcp.go`](../modules/oidcserver/mcp.go) 的 `verifyMCP` 只將驗證結果放進 `go-sdk/auth.TokenInfo`，並未安裝 `security/identity`、`tenancy` 或 `scope`，且 `Extra` 缺少 `grant_id`。

新版採用**最小加法、零破壞**的橋接設計：

1. **既有 `identity.KeyDelegation` 保持原狀**：不放寬 API Key 專用不變條件。
2. **`modules/oidcserver/mcp.go` 最小相容增量**：
   - 在 `verifyMCP` 回傳的 `auth.TokenInfo.Extra` 中補入 `"grant_id": claims.Grant`（保留既有 `"tenant"`、`"client_id"`、`"owner"` 不變）。
   - 另匯出唯讀查核介面 `MCPGrantChecker`（依 `(tenant, client_id, grant_id, subject, resource)` 唯讀確認 grant 未撤銷且未過期），供異步核准恢復時重驗原授權來源，避免以背景服務較高權限繞過已撤銷的 OAuth 同意。
3. **`modules/mcp` 的 `TokenBridge`**：
   - 以可信 `identity.Verifier`（擬新增方法標籤 `MethodOIDCMCP = "oidc_mcp"`）將已由 `ProtectMCP` 驗證完畢的 `auth.TokenInfo` 註冊進 `identity.Pipeline`，正式安裝 `security/identity` 主體、租戶與 `assurances`，確保 downstream 的 `tenancy.Identity`、`scope.Registry`、`policy.GrantAuthorizer`、`platform/audit` 與 `persistence/idempotency` 全數一致運作。
   - 在 `modules/mcp` 以 package-private `ambient.Var[OAuthDelegation]` 記錄不可偽造的 `{ClientID, GrantID, Resource, Scopes, FixedOwner}`（**非秘密中繼資料**）。
   - 提供 `OAuthCeilingAuthorizer` 裝飾器：包裝 `policy.Authorizer`，**交集檢查**「OAuth scope 允許的工具集合（或宣告之對應 OAuth scope）」與「panGOlin 當前 Permission」，且當 `FixedOwner` 非零時強制 `scope.Current(ctx).Ref == FixedOwner`。**OAuth scope 永遠只收窄、絕不授予權限；OAuth 同意絕不取代工具核准。**
   - **多組織 `mcp.access` 契約**：多組織 MCP Client（含一般使用者 Client 與 DCR Client）不鎖入 `oidcserver.Config.Owners`，因此 [`modules/oidcserver/mcp.go`](../modules/oidcserver/mcp.go) 呼叫 `Authorize(Action: "mcp.access")` 時 `Access.Owner` 為零值；宿主該回呼應僅驗證「該使用者於本租戶是否允許使用 MCP」，不得因 `Owner` 為空誤拒，亦不得將單一組織的唯讀／寫入角色寫死於 Client。單一 OIDC 登入承載使用者 MCP 能力天花板，各組織實際讀寫權限由每次工具呼叫透過 `scope.Registry.Bind` + `policy.Authorizer` 即時裁決。

### 4.2 當前授權、Scope 再准入與 UOW 不變條件

- **入口與提示順序**：`Trace／Timeout → 有界讀取 → 可信認證（安裝 identity） → Resolve Tenant → Resolve/Bind Scope → Entry Policy → 嚴格解碼與 DTO Validate →（如需）核准檢查 → 頂層 UOW（scope.Admit 再准入）→ 交易內 Permission + ResourcePolicy → 冪等預留/重播 → Work → 確認 Commit`。
- **禁止猜測組織**：工具參數或請求中若無法唯一決定目標 `ScopeRef`，一律回傳 `SCOPE_REQUIRED`；路由／Header／`_meta`／參數提示彼此衝突時一律回傳 `SCOPE_HINT_CONFLICT`。
- **委派與撤權**：工具清單（`tools/list`）、直接呼叫（`tools/call`）、核准決定、核准恢復、冪等重播與結果查詢皆獨立重驗當前資格。使用者明確 deny 與祖先 deny 優先；權威離線時 fail-closed。
- **UOW 邊界**：每個頂層 UOW 均由 Manager 在 callback 前呼叫 [`scope.Admit`](../security/scope/tenant.go) 重驗權威 revision；`Required`、`Nested`、`RequiresNew` 均不得切換 Principal、Tenant 或 ScopeRef。跨租戶／跨組織工作一律先 [`uow.Detach`](../persistence/uow/README.md)（僅脫離舊 UOW，不移交授權）再以新情境重新認證與 `Bind`。子操作失敗標記最近的 Nested 或根 rollback-only，須依 [`uow.RollbackStatus`](../persistence/uow/nested.go) 判定；**只有 Manager 確認根交易提交成功後才可輸出寫入成功**。

### 4.3 `persistence/idempotency.Store` 授權對齊（關鍵實碼修正）

查核 [`persistence/idempotency/store.go`](../persistence/idempotency/store.go) 確認：`Store.Execute` 與 `Store.Query` 均會以傳入的 `operation` 字串直接呼叫 `s.authorize(ctx, operation)`。因此 `aitools` 強制約束：

1. **`IdempotencyOp` 授權映射**：預設 `IdempotencyOp` 必須等於該工具已註冊的 `Permission`；若宿主因命名規範需區分兩者，必須在組裝期透過顯式 `OperationAuthorizer` 將 `IdempotencyOp` 映射回對應工具的當前 `Permission` 檢查，**否則啟動封存失敗**（杜絕執行期意外 403 或授權漏檢）。
2. **正規化 JSON 指紋**：搭配 `persistence/idempotency.Store` 時，`CommandSpec.Fingerprint` **必須傳入正規化的 JSON 位元組**，內容固定包含 `{tool_name, tool_version, schema_hash, owner, input}`。Runner 原樣交給 `Store.Execute`，由 Store 內部計算 `CanonicalFingerprint`。**禁止傳入已雜湊位元組或空白 `{}`**（避免同 key 不同輸入穿透）。
3. **中性結果查詢 Port（`ResultReconciler`）**：由於 [`application.IdempotencyExecutor`](../application/runner.go) 僅定義 `Execute`，不具 `Query` 方法，`modules/aitools` 另定義中立的 `ResultReconciler` Port（`Query(ctx, operation, key) (ReconcileResult, error)`），由 `persistence/idempotency.Store` 轉接。對帳時必須於**新的已授權 `ReadOnly` UOW** 內呼叫；只有 `State == "succeeded"` 且成功解保護時才可視為完成，`unknown`、`in_progress`、`expired` 均不得推定已回滾。

---

<a id="s-5"></a>

## 5. 核准工作流、官方三庫持久化與故障矩陣

### 5.1 框架提供官方三庫 `ApprovalStore`（僅 UI 歸應用）

修正舊版「要求應用自寫最複雜的併發儲存」的責任倒置：
- **框架交付**：
  1. `aitools.ApprovalStore` 中立 Port。
  2. `aitools.MemoryApprovalStore` 參考實作（**僅限測試或明示不支援跨程序恢復的單節點情境**；未配置持久化 Store 且宣告需跨節點恢復時，執行前拒絕）。
  3. **`modules/aitools/database` 官方三庫 Adapter**（PostgreSQL／MySQL／SQLite，遷移 `4950001_aitools_approvals.sql`，PG 啟用 `ENABLE` + `FORCE ROW LEVEL SECURITY` 與 `pangolin_app` role）。
- **應用／`pangolin-ui` 責任**：核准管理畫面、通知介面與自訂核准人分派規則。

### 5.2 純 Domain 狀態機 + UOW CAS 轉移（避開 `statemachine.Fire` 限制）

不強制透過要求活動 ReadWrite Transactional UOW 的 [`platform/statemachine.Runner.Fire`](../platform/statemachine/statemachine.go) 綁死非交易／記憶體實作。核准狀態規則以**純 Domain 轉換函式** `approval.Transition(current, event, now) (next, error)` 表達（零 DB、零 I/O），再由 `ApprovalService` 於 `ReadWrite` Transactional UOW 內以 `expectedRevision` 樂觀鎖 CAS 寫入，並於同一交易寫入必要 [`platform/audit`](../platform/audit/README.md) 紀錄。

| 現態 | 合法轉移 | 保護條件與並發 fencing |
|---|---|---|
| `Pending` | `Approved` / `Rejected` / `Cancelled` / `Expired` | 核准／拒絕者須具目標 Scope 的核准權（`aitools.approval.decide`）；全部轉移以 `expectedRevision` 條件更新競爭，僅一方成功 |
| `Approved` | `Executing` / `Expired` / `Invalidated` | 認領前重驗：未過期、工具版本與 `SchemaHash` 未變、參數摘要一致、原發起人與授權來源（如 OAuth `grant_id`／API Key `credential_id`）仍有效且具現行權限；成功寫入唯一 `claim_token` 與新 `revision` 取得一次執行權 |
| `Executing` | `Succeeded` / `Failed` / `Unknown` | 僅持有對應 `claim_token` 的工作者可寫回終態；逾時、斷線或程序中斷**不得推定回滾**，須轉 `Unknown` 或保持待對帳 |
| `Unknown` | `Succeeded` / `Failed` | 僅經授權對帳（`ResultReconciler` 查原 `IdempotencyKey` 或人工確認遠端狀態）後更新；無法判定時永久保持 `Unknown`，禁止盲目重送 |
| `Rejected` / `Cancelled` / `Expired` / `Invalidated` / `Succeeded` / `Failed` | （終態） | 嚴禁再次消耗同一核准；重新申請必須建立新 `ApprovalID` 並保留 `ParentApprovalID` 追溯關聯 |

**必備綁定欄位**：`ApprovalID`、`Owner (ScopeRef)`、`Initiator (PrincipalRef)`、`Actor (*PrincipalRef)`（代入情境）、`AuthSourceRef`（非秘密：`method`、`client_id`、`grant_id`、`credential_id`）、`WorkspaceID`、`RunID`、`CallID`、`ToolSource`、`ToolName`、`ToolVersion`、`SchemaHash`、`ArgsDigest`、`EncryptedArgs`（由 `keyring.EnvelopeEncryptor` 以 `tenant|kind|id|approval_id|tool_name` 為 AAD 加密）、`IdempotencyOp`、`IdempotencyKey`、`ExpiresAt`、`DecidedBy`、`DecidedAt`、`DecisionReason`、`ClaimToken`、`Revision`。

- **低風險自動化守衛**：`AllowAutoApprove == false`（預設）的寫入工具，任何政策層皆**無法**關閉核准；若設定企圖關閉，拒絕並記錄安全事件。未分類或外部 MCP 工具一律不得推定為唯讀。
- **選配 `platform/jobs` 恢復整合**：背景到期掃描與核准後異步恢復可選配 [`platform/jobs`](../platform/jobs/jobs.go)，透過 `jobs.Job.CredentialID` 與 `AuthSourceRevalidator` 同時重驗執行服務身分與原發起人／委派來源。

### 5.3 故障矩陣

| 故障或競爭場景 | 可觀察系統結果 | 恢復與對帳策略 |
|---|---|---|
| 權威離線、撤權、錯 owner | 拒絕執行與讀取結果，業務呼叫數 = 0 | 保持 fail-closed；不得回傳舊快取或已撤權資料 |
| 雙節點同時認領同一 `Approved` 紀錄 | 僅一方 CAS 成功取得 `claim_token` | 敗方收到衝突並停止；過期工作者憑舊 token 無法覆寫狀態 |
| 已認領（`Executing`）後程序中斷 | 不因逾時推定未執行 | 恢復流程先以原 `IdempotencyKey` 呼叫 `ResultReconciler`，查無結果仍標 `Unknown` 待對帳 |
| `Required` 子失敗或必要 `Audit` 寫入失敗 | 所屬交易整筆回滾，絕不回報成功 | 保留原始 cause；失敗安全事件經獨立 `SecurityLog` 寫出 |
| `UOW_COMMIT_UNKNOWN` | 回傳可識別 `UOW_COMMIT_UNKNOWN`，核准記為 `Unknown` | 授權後以原 `IdempotencyKey` 查新唯讀 UOW；查無紀錄不代表已回滾 |
| Commit 成功後回應／串流中斷 | 已提交狀態與核准 `Succeeded` 不變 | 以原操作識別查詢結果，嚴禁重做已確認寫入 |
| 外部 MCP 呼叫回應遺失 | 標記 `Unknown` 待對帳 | 無遠端冪等或查詢保證時**嚴禁自動重送** |
| 取消、逾時、清理失敗 | 區分主要錯誤與清理錯誤（保留 `errors.Is/As`） | 獨立有界 `context.WithoutCancel` 清理，絕不覆寫已確認提交結果 |

---

<a id="s-6"></a>

## 6. 雙向 MCP Server／Client、多組織目標解析與傳輸加固

### 6.1 三種 MCP Scope 模式（解決 `ProtectMCP` 單一路徑限制）

因應 [`modules/oidcserver/mcp.go`](../modules/oidcserver/mcp.go) 強制單一精確資源路徑 `u.Path`，`modules/mcp` Server 顯式支援三種 Scope 模式：

| 模式 | 適用場景 | 目標解析規則 |
|---|---|---|
| `ScopeModeTenantOnly`（純租戶部署預設） | 純租戶部署 | 綁定 `{TenantID, "tenant", TenantID}`；拒絕任何非租戶 Scope 提示 |
| `ScopeModeMultiOrg`（**啟用組織模組時的標準預設**） | 一般使用者以單一 MCP 安裝操作同租戶下 1 個或多個具不同權限的組織 | (1) 若 `Extra["owner"]` 已固定則仍不可逃逸；(2) **租戶級工具**（`AllowedScopeKinds` 含 `"tenant"` 且請求未帶組織目標）：自動呼叫 `scope.Registry.Bind` 綁定已認證使用者的 `{TenantID, "tenant", TenantID}`（滿足如 `ListMyOrganizations` 內部 `actorFromContext` 必須已綁定 Scope 的實碼要求）；(3) **組織／企業級工具**：經 `ScopeSelector` 讀取可信來源：(a) HTTP Header `X-Scope-Kind`／`X-Scope-ID`、(b) MCP `_meta["pangolin/scope"]`、或 (c) **預設啟用的協定層剝離式目標 Scope 參數信封**（於解碼業務 DTO 前由 `modules/mcp` 抽取、驗證並呼叫 `scope.Registry.Bind` 後剝離，不進入業務 DTO，維持「業務 DTO body 不可搬移 owner」原則）；(4) 多來源同時存在但值不同一律回 `SCOPE_HINT_CONFLICT`；缺目標且工具需組織／企業 Scope 時回可行動的 `SCOPE_REQUIRED`（提示先呼叫組織探索工具並指定目標組織），**即使使用者目前僅屬唯一一個組織也不靜默猜測**（避免原組織遭替換為新組織時靜默誤寫，並符合 [實作規範書 §7.10](panGOlin-framework_實作規範書.md#L1134)「沒有選使用者第一個組織的預設」規則；實務上 AI 透過組織探索工具取得清單後，單組織時自動帶入、多組織時依語意指定或詢問使用者，從 1→N 組織零重裝自然銜接） |
| `ScopeModeFixedOwner` | 僅限少數刻意鎖死單一組織／企業的專用整合或機器人 Client（`Extra["owner"]` 非零），不作為一般多組織使用者的預設 | 強制綁定該固定 `ScopeRef`；若請求另帶不同目標提示一律 `SCOPE_HINT_CONFLICT` 拒絕 |

> **組織探索與能力查詢工具**：框架不內建也不硬依賴 `modules/organization`。啟用組織模組的宿主可透過 `aitools.RegisterQuery` 註冊兩個標準工具：
> 1. **組織清單工具**（`AllowedScopeKinds: ["tenant"]`，自動綁定使用者租戶 Scope，內部呼叫 `modules/organization/contracts.Management.ListMyOrganizations`，回傳目前有權存取的組織清單）。
> 2. **可選的組織有效能力查詢工具**（需綁定指定組織 `ScopeRef`，回傳該使用者在該組織內實際可用且啟用的工具與唯讀／需核准狀態，讓單一 MCP 連線能在 Admin 與 Viewer 組織間精準判斷而不必盲目試誤）。

### 6.2 `tools/list`、`tools/call` 與待核准回應契約

- **`tools/list`**：
  - 在已綁定單一固定組織（`ScopeModeFixedOwner` 或請求已透過 Header 綁定單一組織）時，僅列該組織有效允許且使用者有權列舉的工具。
  - 在 `ScopeModeMultiOrg` 且尚未預綁固定組織時（標準 MCP Client 連線初始化場景），**列出部署已啟用 Scope Kind 相容、具 `ExposeMCP` 且未標記 `HideWithoutScope: true` 的系統靜態工具**（組織級工具自動由 MCP 層附帶剝離式目標 Scope 信封 Schema），使單一 MCP 連線在 1→N 組織及權限變動下皆可直接運作而無須重連或重裝；**嚴禁**在未綁定特定組織時洩漏任何單一組織私有的 Workspace 覆寫、動態外部工具或業務資料，也不做跨組織資料聯集。
  - 分頁游標以 HMAC 綁定原 `Principal`、`Tenant`、`ScopeRef` 與目錄／政策版本，過期或異動要求重新列舉。
- **`tools/call`**：一律重驗當前身分、目標 `ScopeRef`、OAuth 天花板、panGOlin Permission、工具版本與 `ToolPolicy`。即使 `tools/list` 列出了系統靜態寫入工具，在僅具唯讀權限的組織 B 呼叫時仍會於 `scope.Registry.Bind` + `policy.Authorizer` + `ToolPolicyStore` 階段即時拒絕（`PERMISSION_DENIED`），零業務執行且不影響組織 A。若需核准且尚未核准，回傳 MCP `isError=true` 與穩定擴充結構：`code: "APPROVAL_REQUIRED"`、明確「尚未執行」訊息、以及不具授權力的 `approval_id`（不假定所有外部 IDE 皆可自動續接，也不以自動重試輪詢人審）。
- **錯誤分類**：協定層錯誤（JSON-RPC error）與工具業務錯誤（`isError=true`）分離；僅輸出穩定代碼與安全訊息，絕不回傳 SQL、堆疊、內部 cause、秘密或其他 owner 存在性。成功之結構化輸出須驗證符合宣告的 Output Schema。

### 6.3 HTTP 掛載與 SSE 串流逾時加固（對齊 ADR24／ADR25）

- **安全標頭隔離**：依 [ADR24](../docs/adr/ADR24-middleware-and-options.md) §7，將 MCP Streamable HTTP 端點透過 `transport/http.Application.BuildAround` 或獨立群組掛載於通用 `SecurityHeaders` 鏈之外，保留 [`ServerParticipant.Wrap`](../transport/http/server.go) 在最外層與 `oidcserver.ProtectMCP` 的 RFC 9728 探索／Bearer 驗證邊界。
- **WriteTimeout 防護**：現行生成宿主 [`internal/scaffold/assets/common/internal/app/app.go.tmpl`](../internal/scaffold/assets/common/internal/app/app.go.tmpl) 預設 `http.Server.WriteTimeout: 6 * time.Second`。MCP Streamable HTTP SSE 回應必須在 Handler 內使用標準庫 `http.NewResponseController(w).SetWriteDeadline(...)` 依心跳間隔展延或解除寫入期限（仍保留頂層 `ctx` 取消與 `ServerParticipant` Drain 上限），避免 SSE 連線被預設 6 秒腰斬。
- **DCR 選配**：沿用 OP-007 預設關閉；DCR 與管理 API 分離，不因啟用 MCP 自動開啟。

### 6.4 Stdio Server 與雙傳輸 Client 安全邊界

- **Stdio Server**：強制 `stdout` 專供 MCP JSON-RPC 訊息，將所有 `slog`／診斷輸出重導向 `stderr`；由宿主顯式注入可信身分與 Scope 解析器，缺少身分時受保護工具拒絕執行。
- **HTTP Client SSRF 與憑證隔離**：對齊 [`modules/webhook/webhook.go`](../modules/webhook/webhook.go) 的 dial-time 防護，阻擋 loopback、RFC1918、CGNAT、link-local／雲端 metadata、NAT64、保留網段與未授權 HTTP scheme（除非宿主在 `Options` 白名單明確放行本機或私網目的地）；禁用自動跟隨不信任重導（且跨 origin 重導絕不轉送 `Authorization`）；**嚴禁轉送入站使用者的 Bearer Token**，僅使用該目的地專屬憑證參照；限制回應大小與請求逾時。
- **Stdio Client 子程序隔離**：僅允許啟動宿主設定白名單內的執行檔與固定參數範本（禁止透過 shell 字串拼接）；環境變數採顯式白名單（絕不繼承宿主 DB DSN、金鑰或環境密鑰）；隔離工作目錄；停止或逾時時執行跨平台程序群組回收（Windows Job Object／程序樹終止，Unix process group SIGTERM → SIGKILL）。
- **外部工具信任邊界**：探索到的外部工具依 `(source_id, remote_tool_name, schema_hash)` 保存可逆本地映射並拒絕衝突。外部描述、Schema 或連線設定改變即失效舊快照，已核准操作不得改指其他工具。外部工具一律標記 `Origin: External`、**不採信遠端 `readOnlyHint` 作為授權或自動核准依據**、預設需核准、遠端回傳內容不得覆蓋本地指令或提升權限，且**禁止自動重新透過本機 MCP Server 對外公開**。

---

<a id="s-7"></a>

## 7. 供應商中立 AI 核心、結構化決策、Agent 執行與安全壓縮

### 7.1 `modules/ai` 能力介面與 `ai.Decide[T]`（零 SDK 依賴）

採小型能力介面，透過 constructor 注入；宣告需要的能力未提供時，固定組態於啟動期失敗，動態 Workspace 於儲存／啟用時拒絕，**禁止靜默降級模型或關閉嚴格驗證**。

- **核心能力介面**：`Generator`（單次生成）、`Streamer`（事件串流）、`StructuredGenerator`（嚴格 JSON 結構化輸出）、選配 `Compactor`（上下文壓縮）。
- **中立 Model IR**：統一 `Message`、`ContentPart`、`ToolCall`、`ToolResult`、`Usage`、`FinishReason`（`stop`／`length`／`refusal`／`tool_calls`／`cancelled`／`incomplete`），不含任何供應商專屬結構。
- **結構化決策 `NewDecisionSchema[T]` + `ai.Decide[T]`**：啟動期以 `modules/aitools/schema` 編譯並驗證 `T` 的嚴格 Schema（失敗即早阻斷），執行期回傳 `DecisionResult[T]{Value, Usage, FinishReason, ResponseID}`。模型拒絕、截斷（`length`）、不完整、Schema 不符、嚴格解碼失敗或取消時，一律回傳明確錯誤，**絕不把零值 `T` 當作有效決策**。此路徑不依賴 `aitools`、`aiagent`、`mcp` 或資料庫。

### 7.2 `modules/ai/openai` 選配子模組

封裝官方 [OpenAI Go SDK](https://github.com/openai/openai-go)，實作上述能力介面：
- 以 Responses API 承載生成、串流、工具呼叫與嚴格結構化輸出（顯式區分 omitted 與 `null`）。
- 支援設定自訂 HTTPS BaseURL（校驗 URL 安全與可選 SSRF 白名單）、組織／專案 ID、金鑰參照、逾時與有界重試（僅限確定未生效的暫態錯誤）。
- 實作選配 `Compactor`：支援 `context_management` 自動門檻壓縮與應用主動呼叫 `Compact`；同時驗證供應商能力，防止同一版上下文重複觸發壓縮。

### 7.3 `modules/aiagent` 執行迴圈、三層儲存與撤權安全壓縮

**執行迴圈紀律**：
- 支援純對話模式（免工具服務）與工具模式（統一透過 `aitools` 執行本地與外部 MCP 工具）。
- 每輪向 `aitools` 重算目前 `(Owner, Principal, Workspace)` 的有效工具集合；模型輸出的工具名稱僅能經本輪快照映射解析，實際呼叫前再次重驗版本、身分、輸入與有效政策。
- 預設循序執行多筆工具呼叫，逐筆保存 `call_id`、輸入、結果與順序；遇待核准項目即保存進度並暫停於 `WaitingForApproval`。僅在顯式啟用並行時，對可並行的呼叫各開獨立頂層操作（不共用同一 UOW Executor）。
- 強制正有限上限：最大步數（`MaxSteps`）、最大工具呼叫數（`MaxToolCalls`）、Token 預算、單次工具輸出 bytes、總執行期限。

**三層儲存分離（核心修正）**：

| 儲存 Port | 職責與分區鍵 | 一致性與失效規則 |
|---|---|---|
| `ConversationStore` | **供應商中立的可閱讀歷史真源**。鍵：`(Owner, Principal, WorkspaceID/ConfigID, ConversationID)` | 以 `expectedRevision` CAS 更新；**跨輪延續不以 `RunID` 切割對話** |
| `RunStore` | Run 狀態（`Created → Running → WaitingForApproval | PendingReconciliation | Completed | Failed | Cancelled`）、工具呼叫進度、`claim_token`、用量 | 先落盤可識別呼叫，再執行派送；結果保存後才推進下一輪；無持久化 Store 時拒絕宣告可跨程序恢復 |
| `ProviderContextStore`（選配） | 供應商專屬上下文視窗／壓縮快照。強制附帶 `(Provider, Model, AuthRevision, PolicyVersion, ContextRevision)` | **撤權安全規則**：壓縮與寫回以 `expectedRevision` CAS 保護，失敗或衝突保留最新成功版，絕不寫入空值或舊結果；未結束工具呼叫與核准紀錄獨立保存，壓縮不得消耗或重做工具；**權限、模型、供應商、憑證或資料政策任一異動時，舊壓縮快照即刻失效**，改由當前仍有權讀取的中立歷史重建，或開啟空白上下文 |

**串流與跨程序通知**：
- 有界緩衝 `EventSink`（事件含 `RunID`、`Owner ScopeRef`、`Seq`）：涵蓋開始、文字增量、工具選擇與結果、待核准、恢復、壓縮與終態。接收端逐筆重新驗證存取權並依 `Owner` 顯示，防止 A→B 切換時晚到事件串入錯誤對話。
- `modules/aiagent/http` 提供 SSE 端點（使用 `http.ResponseController` 管理寫入期限，與宿主 `WriteTimeout` 相容）。斷線不代表命令回滾。
- 跨程序可靠通知一律走版本化 Integration Event + Outbox（不依賴 SSE 或完成回呼）。
- **零長交易鐵律**：呼叫 LLM、呼叫外部 MCP、等待人工核准期間，**絕不持有** UOW、DB 連線、Rows、Operation DI Scope 或已結束的 HTTP Context。

---

<a id="s-8"></a>

## 8. 可選 Workspace、批次工具政策繼承、三庫資料模型與運維

### 8.1 Workspace 管理邊界

- 程式提供不可變、具穩定識別與 SemVer 的 `Template`。
- 具目前 owner 管理權的使用者可依範本建立多個 `Workspace`，自訂模型、指令、工具覆寫與外部 MCP 連線設定（密鑰一律僅存受控參照，如 KeyRing／環境／Vault ID）。
- 獨立註冊四類 Permission：`aiworkspace.use`、`aiworkspace.manage`、`aiworkspace.connections.manage`、`aitools.approval.decide`。**管理權不自動取得他人對話、業務資料或明文密鑰**。
- 所有更新比對 `revision`；停用 Workspace 後立即阻擋新請求，並在進行中 Run 的下一輪操作與核准恢復時重新判斷；範本或工具升版不自動擴張既有授權。

### 8.2 工具政策解析優先序（修正 `IsLocked` 與鍵爆炸問題）

將**不可覆寫的硬天花板**與**可繼承覆寫值**嚴格分離：

1. **硬天花板（任何層皆不可突破）**：
   - panGOlin Permission（含顯式 deny 與祖先 deny）
   - `platform/features`（`Ceiling: true` 之布林／配額上限）
   - 程式碼宣告之 `Exposure` 邊界
   - 程式碼宣告之 `AllowAutoApprove == false`（寫入不可被政策關閉核准）
   - **`platform/settings` Locked Configuration（`Service.IsLocked(key) == true`）**——對齊 [`platform/settings/management.go`](../platform/settings/management.go) 實碼，確保鎖定鍵高於包含 `Workspace` 在內的所有可變層
2. **粗粒度 AI 開關**（走 `platform/settings`，靜態少數 key）：如 `ai.enabled`、`ai.mcp.enabled`、`ai.tools.default_auto_approve_low_risk`，直接支援 `WithConfiguration`／`WithLockedConfiguration` 與 `Inspect` 解析鏈。
3. **逐工具細粒度政策**（走專用批次可讀 `ToolPolicyStore`，同時涵蓋靜態與動態外部 MCP 工具，避免靜態 Setting 鍵爆炸與每輪 `2N` 查詢）：每筆工具的 `Enabled` 與 `RequiresApproval` **各欄獨立解析**，由高至低取第一個有效設定值（`false` 為有效覆寫，清除即回復繼承）：

| 優先序 | 來源 | 說明 |
|---|---|---|
| 1 | `Workspace` | 僅套用目前 owner 該 Workspace 實例之明示欄位 |
| 2 | `Current Scope` | `org.organization`、`org.enterprise` 或 `tenant` 只讀自身設定 |
| 3 | `Parent Enterprise` | 僅隸屬企業的 Organization；經可信 [`settings.Ancestry`](../platform/settings/settings.go) 解析，獨立組織跳過，權威故障 fail-closed |
| 4 | `Tenant` | 非租戶 Scope 時追加此層 |
| 5 | `Global` / 未鎖定 `Config` / `Code Default` | 最後回退至程式碼宣告預設值 |

解析失敗或版本無法確認時一律拒絕放行，不得沿用舊快取。`Tenant`、`Enterprise`、`Organization` 仍各自隔離業務資料，政策繼承絕不擴大資料存取範圍。

### 8.3 三庫資料模型與遷移規劃

嚴格遵守框架遷移號 `< 5000000` 區間（接續既有最新 [`4940001_oidc_records.sql`](../modules/oidcserver/database/migrations_postgres/4940001_oidc_records.sql)），採用 Entity-First 與方言中立 Repository（`database.EntityMeta[T]`、`persistence/datafilter`、`database.DialectFromConfig`、`database.Current(ctx)` 感知活動 UOW）：

| 遷移編號 | 擁有套件 | 資料表（PG Schema 例） | 隔離與關鍵約束 |
|---|---|---|---|
| `4950001_aitools_approvals.sql` | `modules/aitools/database` | `pangolin_aitools.approvals` | **ScopeAware**；參照中立 `pangolin.resource_scopes(tenant_id, scope_kind, scope_id)`；含 `approval_id`、`initiator`、`auth_source_ref`、`tool_version`、`schema_hash`、`args_digest`、`encrypted_args`、`idempotency_op/key`、`status`、`claim_token`、`revision`、`expires_at` |
| `4950002_aiagent.sql` | `modules/aiagent/database` | `pangolin_aiagent.conversations`、`messages`、`runs`、`tool_calls`、`provider_contexts` | **ScopeAware**；複合唯一鍵與外鍵含完整 `(tenant_id, scope_kind, scope_id)`；`provider_contexts` 記錄 `(provider, model, auth_revision, policy_version, context_revision)` |
| `4950003_aiworkspace.sql` | `modules/aiworkspace/database` | `pangolin_aiworkspace.workspaces`、`tool_policies`、`mcp_connections` | **ScopeAware**；`tool_policies` 支援批次依 `(owner, workspace_id, ancestor_chain)` 讀取；`mcp_connections` 僅存密鑰參照與允許目的地設定 |

- **PostgreSQL**：所有業務表啟用 `ENABLE` + `FORCE ROW LEVEL SECURITY`，使用 transaction-local `app.tenant_id` / scope 設定；應用角色不得為 superuser、table owner 或具 `BYPASSRLS`。
- **MySQL 8.4／SQLite**：於 Repository 查詢、複合唯一鍵與外鍵層精確執行相同 `(tenant_id, scope_kind, scope_id)` 隔離與樂觀鎖 CAS。
- **不依賴 Organization 私表**：僅參照中立 `pangolin.resource_scopes`；未完成核准／Run 或非 Tenant 資料存在時，阻擋移除模組或降級為 `tenant-only`。
- **歷史遷移不可變**：既有 `4940001` 以前遷移絕不修改；API 啟動只檢查相容性，不在啟動期自動跑 migration。

### 8.4 可觀測性、遮罩與時鐘紀律

- **稽核**：必要業務稽核與狀態異動同一交易寫入 `platform/audit`；失敗安全事件（越權、SSRF 阻擋、簽章／Schema 拒絕、撤權後恢復）經獨立 `SecurityLog` 寫出。
- **敏感資料遮罩**：預設遮罩 Prompt、工具參數、密鑰、壓縮項目、遠端錯誤內文與敏感回傳。Metrics 嚴禁使用 `tenant_id`、`org_id`、`principal_id`、`conversation_id`、`run_id` 作為無界標籤。
- **統一可注入時鐘**：所有新增套件與 2 個巢狀子模組強制注入 Host 的 `clock.Clock`／`clock.TimerClock`（用於核准期限、壓縮保留、退避與排程），禁止直接呼叫 `time.Now`／`time.Sleep` 或 SQL `NOW()`／`CURRENT_TIMESTAMP`，受 `tools/archguard` 5 條時鐘規則自動把關。

---

<a id="s-9"></a>

## 9. 分期交付路線圖（Stage 0 Spike → Stage 1–4）

每個 Stage 均交付可獨立編譯、測試與使用的能力，降低單次整合風險：

| 階段 | 工作包 | 前置相依 | 主責套件／範圍 | 可驗證 Exit Gate（獨立交付價值） |
|---|---|---|---|---|
| **Stage 0** | **S0 技術 Spike** | 現行 `072132e` | 隔離工作樹驗證：(1) `oidcserver` `Extra["grant_id"]` + `identity.Pipeline` 橋接；(2) `go-sdk v1.9.1` `_meta`/Header 與 `ResponseController` SSE；(3) `openai-go` Responses 嚴格 Schema + `Compact` 實測；(4) ADR22 VO → JSON Schema | 產出最小可重現驗證紀錄與依賴清單審查草案，消除所有未知 SDK 假設 |
| **Stage 1** | **WP1 契約與治理定位** + **WP2 工具核心與 Schema** + **WP3 `modules/ai` 與 `openai`** | S0 | 實作規範 §19／里程碑附節、`modules/aitools`、`schema`、`toolhttp`、`modules/ai`、`modules/ai/openai` | **可獨立使用 `aitools` + `toolhttp` + `ai.Decide[T]`**；零改 `transport/http/endpoints.go`；純框架／純 Decision 消費者獨立編譯通過；`toolhttp` 與直接註冊行為一致；`openai-go` 子模組通過 ArchGuard 與授權檢查 |
| **Stage 2** | **WP4 核准三庫持久化** + **WP5 雙向 MCP** | WP2（MCP Client 可自 WP1 並行） | `modules/aitools/database`（`4950001`）、`modules/oidcserver/mcp.go`（最小加法）、`modules/mcp` | **可獨立部署企業級多組織 MCP Server／Client 與人審核准**；真三庫 + PG `FORCE RLS` 驗證 CAS／`claim_token`／Unknown 對帳；HTTP／stdio 雙向互通、SSRF 與程序群組回收通過 |
| **Stage 3** | **WP6 多輪 Agent 與安全壓縮** | WP3、WP4（外部工具整合另依 WP5） | `modules/aiagent`、`modules/aiagent/database`（`4950002`）、`modules/aiagent/http` | **可部署完整 AI Agent**；純對話與工具模式皆可組裝；三層儲存分離、撤權／換模型使壓縮快照失效重建、A→B→A 零串頁、外部 I/O 零 UOW 佔用、SSE 與有界停機通過 |
| **Stage 4** | **WP7 Workspace 與批次政策** + **WP8 全倉累積驗收** | WP1–WP6 | `modules/aiworkspace`、`modules/aiworkspace/database`（`4950003`）、範例、三語系 Docusaurus 文件、`standard.json`／`invariants.json` 登錄 | 三種 Profile（`tenant-only`／`organization-enabled`／`replacement-contract`）、真三庫、T1–T7 門檻與四組獨立消費者皆取得同 commit 完整證據 |

---

<a id="s-10"></a>

## 10. 驗收矩陣、跨模組不變量與倉庫治理對接

### 10.1 需求與驗收案例（`AI-001`–`AI-012`／`AI-A01`–`AI-A12`）

> 比照 [`實作規範書 §18`](panGOlin-framework_實作規範書.md#s-18) OIDC Server 前例，正式落地時擬以增量章節（§19）與里程碑規劃書附節收錄，**不動既有核心 104 需求／602 子測的 [`scripts/release_manifest.py`](../scripts/release_manifest.py) 鎖定範圍**。

| 需求／案例 | 主責 | 可判定刺激與預期結果 |
|---|---|---|
| `AI-001`／`AI-A01` | WP1 | 分別編譯四種獨立消費者（純框架、純 Decision、純 MCP Client／Server、完整 Agent）。缺必要 Port、循環、SDK 滲漏、反向依賴 `transport/http` 均拒絕；啟動失敗與停機只清理一次 |
| `AI-002`／`AI-A02` | WP2 | 同一定義投影 `toolhttp` 與直接註冊 `aitools` 的 Query／Command。交錯執行時各自只見自身 DTO 與交易情境；Query 拒 body；嚴格 JSON 拒空白、`null`、重複鍵、折疊碰撞、未知欄位、尾隨資料；`any`／`map[string]any`／非法遞迴於啟動拒絕；ADR22 VO `JSONSchemaProvider` 正確投影 |
| `AI-003`／`AI-A03` | WP2 | 列出後撤權、Bind 後改 revision、OAuth `grant_id` 撤銷、委派越界、跨租戶同 ID、企業治理角色讀組織內容、權威離線。未准入業務呼叫數 = 0；既有 `KeyDelegation` 行為不變 |
| `AI-004`／`AI-A04` | WP2 | 驗證 `ExecutionManaged`（`AuthzTimingBeforeAndInUOW` + 交易內 `ResourcePolicy`）與 `ExecutionSelfManaged`（拒嵌套活動 UOW）。驗證 `IdempotencyOp` ↔ Permission 授權映射、正規化 JSON `Fingerprint`、同鍵重播、異內容 `IDEMPOTENCY_CONFLICT`、撤權後不可重播與 `ResultReconciler` 唯讀對帳 |
| `AI-005`／`AI-A05` | WP4 | 寫入預設必經核准且不可被政策關閉（除非 `AllowAutoApprove: true`）。`Pending` 核准／拒絕／取消／過期併發競爭僅一方成功；工具改版、`SchemaHash` 變更、參數竄改、撤權或 `grant_id` 失效阻擋執行；雙節點僅一方取得 `claim_token` |
| `AI-006`／`AI-A06` | WP4 | `Executing` 後中斷、Commit 前後失聯（`UOW_COMMIT_UNKNOWN`）、必要 Audit 失敗、Required 回滾。獨立連線核對核准狀態、業務資料、Audit、Outbox 與冪等表；未知結果絕不盲目重送 |
| `AI-007`／`AI-A07` | WP5 | `ScopeModeTenantOnly`／`MultiOrg`／`FixedOwner` 三模式搭配 `oidcserver.ProtectMCP` 實測。單一使用者單一 MCP 安裝在 `ScopeModeMultiOrg` 下完整驗證「僅屬組織 A → 新增權限不同的組織 B（A Admin / B Viewer）→ 移除 A 改加入 C」演進全程零重裝、零重登；驗證 `mcp.access` 零值 `Owner`、租戶級 `ListMyOrganizations` 自動綁定 `tenant` Scope、`tools/list` 列出系統靜態工具（含剝離式信封、隱藏 `HideWithoutScope`、不洩漏組織私有覆寫）、剝離信封不污染業務 DTO、在 B 呼叫寫入工具即時拒決且不影響 A、缺目標回 `SCOPE_REQUIRED`（含僅有單一組織時不靜默猜測）、衝突回 `SCOPE_HINT_CONFLICT`、固定 owner 不可逃逸，並沿用 OP-A06／OP-A07 |
| `AI-008`／`AI-A08` | WP5 | Streamable HTTP 與 stdio 雙向互通。驗 SSE 不受預設 6s `WriteTimeout` 腰斬、stdio `stdout` 零雜訊、執行檔與環境變數白名單、程序群組回收、dial-time SSRF 阻擋私網／metadata、重導不轉送憑證、不轉送入站 Bearer、同名／Schema 異動失效、遠端 `readOnlyHint` 不授權、外部工具不自動轉公開 |
| `AI-009`／`AI-A09` | WP3 | `ai.Decide[T]` 正常、拒絕、截斷、不完整、nullable 與省略區分、非法型別與取消。失敗均回錯且不回傳有效零值 `T`，零業務副作用 |
| `AI-010`／`AI-A10` | WP3、WP6 | 自動門檻與顯式 `Compact` 壓縮後續接保留工具呼叫配對；壓縮失敗／衝突寫回保留最新版；撤權、換模型／供應商或憑證異動時舊壓縮快照即失效並由授權中立歷史重建；A→B→A 零混用 |
| `AI-011`／`AI-A11` | WP6 | 多工具中途暫停、重啟恢復、取消與限額超限。外部 LLM／MCP／人審等待期間活動 UOW／連線數 = 0；已完成工具不重做、未知者待對帳；晚到 SSE 不寫入或顯示於錯誤 Scope |
| `AI-012`／`AI-A12` | WP7、WP8 | 同範本建立兩個 Workspace。驗證 **`IsLocked` 鎖定鍵不可被 Workspace 覆寫**、逐欄覆寫 `false`／重啟用／清除繼承、無父企業跳過、權威故障 fail-closed、動態外部工具批次政策讀取。真三庫（PG 18.7／MySQL 8.4／SQLite）驗 `4950001`–`4950003` 首裝、升級、PG `FORCE RLS` 與 `pangolin_app`、時鐘替換、遮罩與未完成工作阻擋卸載 |

### 10.2 跨模組不變量（`INV-AI-001`–`INV-AI-006`）

交付時必須正式登錄至 [`tests/quality/invariants.json`](../tests/quality/invariants.json)（對應 `tests/usecases/manifest.json`，由 `scripts/regression_governance.py` 與 `scripts/usecase_evidence.py` 檢核，而非停留於文件表格）：

| 不變量 | 主責 | 生效時點與禁止結果 | 獨立判定依據 |
|---|---|---|---|
| `INV-AI-001` | `modules/aitools` | 每次清單、呼叫、恢復、重播與查詢均須通過當前 panGOlin 授權與 OAuth 委派天花板；舊清單／同意／`readOnlyHint` 絕不擴權 | `AI-A02`–`AI-A04`、`AI-A07`（業務呼叫計數 = 0） |
| `INV-AI-002` | `modules/aitools` | 認領以 `expectedRevision` + `claim_token` CAS 成功為界，業務成功以根 UOW Commit 確認為界；禁止混淆兩者或對 `Unknown` 盲目重送 | `AI-A05`–`AI-A06`（競爭勝者 = 1、獨立連線對帳） |
| `INV-AI-003` | `modules/aiagent` | `ConversationStore` 為中立真源；`ProviderContextStore` 綁定 `(Provider, Model, AuthRevision, PolicyVersion, ContextRevision)`，異動即失效且禁止跨 owner 或過期覆寫 | `AI-A10`–`AI-A11`（兩份歷史／事件序／派送次數） |
| `INV-AI-004` | `modules/aiworkspace` | 硬天花板與 `platform/settings.IsLocked` 永遠高於 Workspace；政策版本異動後舊快取不得放行；父層不得讀子層內容 | `AI-A12`（停用失效通知後以權威讀取與異 owner 對照） |
| `INV-AI-005` | `modules/mcp` | 派送前必須通過 SSRF／白名單／憑證隔離與 `(source, name, schema_hash)` 驗證；重導與同名衝突絕不改變接收者或洩漏入站憑證 | `AI-A07`–`AI-A08`（接收端身分、實際請求數、程序回收） |
| `INV-AI-006` | `modules/aiagent` / `modules/mcp` | 模型呼叫、外部 MCP 與人審等待期間活動 UOW／DB 連線／Operation Scope 數量必為 0；停機受 `ServerParticipant` 有界排空且不阻塞於待審任務 | `AI-A08`、`AI-A11`（連線池／UOW 觀測計數與 drain 時間） |

### 10.3 倉庫治理與 T1–T7 門檻對接清單

新增 2 個選配 Go 子模組（`modules/ai/openai`、`modules/mcp`）與根模組套件時，必須同步更新並通過以下自動化門檻：

1. **子模組清單同步**：更新 [`tests/quality/standard.json`](../tests/quality/standard.json) 的 `optional_submodules` 與 [`scripts/usecase_evidence.py`](../scripts/usecase_evidence.py) 的 `OPTIONAL`，確保 [`scripts/test_quality_gate.py`](../scripts/test_quality_gate.py) 與 [`scripts/check_release_versions.py`](../scripts/check_release_versions.py) 動態掃描一致。
2. **依賴與授權審查**：新增的 OpenAI Go SDK、MCP Go SDK 及傳遞依賴須登錄 [`deploy/dependencies.json`](../deploy/dependencies.json) 並通過 `scripts/dependencies.py` 授權白名單審查；`modules/mcp` 的 SDK 版本須與 [`modules/oidcserver/go.mod`](../modules/oidcserver/go.mod) 對齊（`v1.9.1`）。
3. **ArchGuard 靜態護欄**：通過 `tools/archguard:TestFrameworkRepositorySelfCheck`（含動態探索巢狀子模組與 5 條時鐘紀律規則），並新增 AI／MCP／橋接邊界與 SDK 隔離規則。
4. **T1–T7 品質門檻**：
   - **T1**：原始整數 statement coverage 整體 ≥ `92.00%`、每個受管框架 production package（含新套件與 2 個子模組）逐一 ≥ `90.00%`。
   - **T2**：新增原生 `Fuzz*`（嚴格工具 JSON／重複折疊鍵、Schema 編譯器、MCP frame／遊標編碼、SSRF URL 驗證器）。
   - **T3**：對抗式安全負測試（撤權後重播／恢復、OAuth 天花板突破、`IsLocked` 繞過、SSRF／重導竊取憑證、stdio 注入、`readOnlyHint` 欺騙）。
   - **T4**：屏障併發、Linux `-race`、CAS 競爭與故障注入（`UOW_COMMIT_UNKNOWN`、認領後崩潰、壓縮衝突寫回）。
   - **T5**：真實 PostgreSQL 18.7（含非特權 `pangolin_app` + `FORCE RLS`）、MySQL 8.4 與 SQLite 跨引擎測試。
   - **T6**：契約／ArchGuard／四組獨立消費者模組編譯／E2E／三語系 Docusaurus 文件與可編譯範例。
   - **T7**：工具目錄查詢、Schema 驗證與批次政策解析 `Benchmark*` 冒煙測試。
5. **兩段式發版一致性**：所有巢狀可發布子模組的 tag 與根 `vX.Y.Z` tag 由 `.githooks/pre-push` 與 `scripts/check_release_versions.py` 動態檢查，不需硬編寫腳本名單。

---

<a id="s-11"></a>

## 11. 既有實測基線與未驗證邊界

> **證據界線**：以下保留早期評估階段的歷史觀察，僅作為參考前測，**不構成 `072132e` 現行基線下任何 AI／MCP 新增模組的產品驗收證據**。

- **現行倉庫已驗證相關能力（`072132e`）**：
  - `modules/oidcserver` 的 HTTP MCP 保護與 DCR 可於子模組執行：`go -C modules/oidcserver test -count=1 -run '^(TestUC_OP_01_ProviderLifecycle|TestOwnerAcrossNodes)$' .`（使用 Go SDK `v1.9.1`，見 [`modules/oidcserver/mcp_test.go`](../modules/oidcserver/mcp_test.go)）。
  - ADR24 的 `kernel/options`、`transport/http.Application`、`BindService`／`BindHandler` 與 ADR25 的 `StartRootWithVisitor`、`webassets`、`staticfiles`、`views`、HTML Endpoints 已併入 `develop`（`072132e`）。
- **早期歷史前測（`f0f1dba`／`1cad79b`，未重跑於 `072132e`）**：
  - `f0f1dba` 曾以暫時 Go overlay（已清除）驗證同一動態註冊 Client 在同一登入工作階段逐次存取組織 A／B、拒絕無目標與非會員 C、撤權 A 不影響 B。未驗證完整工具目錄、寫入核准、OAuth `grant_id` 橋接或 stdio。
  - `1cad79b` 曾以 `openai-go/v4 v4.12.0` 搭配模擬回應驗證 A／B 切換時的請求隔離，**尚未驗證真實模型的 Responses API 結構化輸出與壓縮行為**。
- **待 Stage 0 Spike 與 Stage 1–4 實際驗證的缺口**：
  1. `oidcserver` `Extra["grant_id"]` 最小增量與 `MCPGrantChecker` 跨節點撤銷重驗。
  2. 多組織單一 MCP 安裝（`tools/list` 靜態工具 + 剝離式目標信封 + 租戶級 `ListMyOrganizations` 工具 + 1→N 組織異質權限切換）與 `oidcserver` `mcp.access` 零值 `Owner` 實測。
  3. `modules/aitools/schema` 支援 ADR22 Value Object、nullable／omitted 區分與 `openai-go` 嚴格 Schema 互通性。
  4. Streamable HTTP SSE 搭配 `http.ResponseController` 在宿主 `WriteTimeout` 與 `ServerParticipant` Drain 下的實測行為。
  5. MCP stdio 跨平台（Windows／Linux）程序群組回收與 `stdout` 零污染驗證。
  6. 官方三庫（PG／MySQL／SQLite）`4950001`–`4950003` 遷移、PG `FORCE RLS`、CAS 競爭、`UOW_COMMIT_UNKNOWN` 對帳與歷史升級測試。
  7. 真實 OpenAI 模型線上行為（Structured Outputs 拒絕／截斷、自動與顯式 `Compact` 配對保留）與模擬測試分開存證。
