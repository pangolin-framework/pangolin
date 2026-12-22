# AI Agent、工具治理、Workspace 與多組織 MCP 使用指南

本指南彙整 panGOlin 0.9.0-dev 新增的 AI／工具／MCP 模組邊界、三方言遷移編號與組裝重點，完整教學與可編譯範例請見 Docusaurus 手冊（`docs/site/content/ai/`）。

## 1. 套件一覽與依賴隔離

| 層級 | 套件 | 獨立子模組／遷移 | 職責 |
|---|---|---|---|
| Schema 核心 | `internal/jsonschema` | 根模組（零外部相依） | 嚴格 JSON Schema 編譯、解碼與未知欄位拒絕 |
| 模型抽象 | `modules/ai` | 根模組（零外部相依） | Provider 中立 IR、4 個能力介面、`ai.Decide[T]` |
| OpenAI 轉接 | `modules/ai/openai` | 嵌套子模組（`go.mod`） | Responses API 實作，零 SDK 型別外洩 |
| 工具與審批 | `modules/aitools`、`schema`、`toolhttp`、`database` | `4950001_aitools_approvals.sql` | Operation-First 目錄、雙執行模式、HTTP 單向投影與持久化審批 |
| MCP 伺服器／客戶端 | `modules/mcp`、`modules/oidcserver/mcp.go` | 嵌套子模組（`go.mod`） | 單一安裝多組織 MCP、OIDC `grant_id` 橋接、SSRF 與 Stdio 防護 |
| Agent Runtime | `modules/aiagent`、`database`、`http` | `4950002_aiagent.sql` | 零持有 UOW 迴圈、審批暫停／續跑、快照校驗與 SSE 轉接 |
| Workspace 與策略 | `modules/aiworkspace`、`database` | `4950003_aiworkspace.sql` | 不可變 SemVer 模板、引用式 MCP 連線與硬上限策略解析器 |

所有單向依賴由 `tools/archguard` 的 `AI_MODULE_ISOLATION` 把關；根目錄 `go.mod` 與 `transport/http/endpoints.go` 維持零更動。

## 2. 多組織單一安裝 MCP 原則

- 使用者僅需安裝單一 MCP 端點並登入一次 OIDC。
- `ScopeModeMultiOrg` 為預設模式，逐呼叫依 HTTP header（`X-Scope-Kind`／`X-Scope-ID`）、MCP `_meta["pangolin/scope"]` 或參數信封 `_pangolin_scope` 綁定目標組織（衝突即回 `SCOPE_HINT_CONFLICT`），並經 `OAuthCeilingAuthorizer` 計算 **OAuth Scopes ∩ 即時組織權限**。
- `oidcserver.ProtectMCP` 提供 `grant_id` 與 `CheckMCPGrant`，搭配 `mcp.GrantRevalidator` 保護延後執行的核准指令。

## 3. 執行期與資料庫安全邊界

- `aiagent.Runner` 在模型 I/O 前拒絕持有執行中 UOW（`uow.ErrBusy`）；啟用 `RequireDurable: true`／`RequireDurableApprovals: true` 時拒絕記憶體型 Store。
- `aiworkspace.PolicyResolver` 硬上限（`platform/features` `Ceiling: true`、`platform/settings` `IsLocked`、`AllowAutoApprove == false`、`OriginExternal`）永不可被 Workspace 或組織規則覆寫。
- `MCPConnection` 僅允許 `keyring://`、`env://`、`vault://` 憑證引用，禁止儲存明文密鑰。
- SSE 端點（`aiagent/http` 與 `mcp.StreamableHTTPHandler`）以 `http.ResponseController` 清除 write deadline，並建議掛載於通用 `SecurityHeaders` middleware 之外（ADR24 §7）。

## 4. 驗證狀態與環境邊界

- 本機已通過 13 個新增正式套件覆蓋率（全數 ≥ 90.0%）、`tools/archguard`、`internal/scaffold`、4 組 consumer build profiles、fuzz 與 benchmark smoke，以及全部 Python 治理與 `tests/verification` 檢查。
- 實機 PostgreSQL 18.7／MySQL 8.4 RLS 整合測試、真實 OpenAI API 端到端呼叫與 Linux `-race` CI 需於對應環境執行。
