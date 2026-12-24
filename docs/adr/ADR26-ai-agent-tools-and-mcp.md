# ADR26：AI Agent、工具治理、Workspace 與多組織 MCP

- **狀態**：Accepted（0.9.0-dev，依[開發計畫](../../design/panGOlin-framework_AI%20Agent%20及工具與%20MCP%20模組開發計畫.md)）
- **影響範圍**：`internal/jsonschema`、`modules/ai`、`modules/ai/openai`、`modules/aitools`（含 `schema`、`toolhttp`、`database`）、`modules/mcp`、`modules/oidcserver/mcp.go`、`modules/aiagent`（含 `database`、`http`）、`modules/aiworkspace`（含 `database`）、`tools/archguard`、`internal/scaffold`

## 決策

1. **四層獨立選配與零根相依膨脹**：拆分為 `zero-ai`、`decision-only`、`tools-mcp-only` 與 `full-agent` 四個採用檔位；根模組 `go.mod` 零新增第三方相依。OpenAI Responses SDK（`modules/ai/openai`）與 MCP Go SDK v1.9.1（`modules/mcp`）各以獨立嵌套 Go 子模組封裝，不讓 SDK 型別外洩。`tools/archguard` 新增無逃生口的 `AI_MODULE_ISOLATION` 規則強制單向依賴隔離。
2. **Operation-First 工具治理與無侵入 HTTP 投影**：`modules/aitools` 以同一份 `QueryDef`／`CommandDef` 服務 Agent、MCP 與 HTTP，經 `Registry.Seal()` 產生不可變 `Catalog`（驗證 SemVer、嚴格 Schema Hash 與 `IdempotencyOp` 權限對應）。`ExecutionManaged` 與 `ExecutionSelfManaged` 並存；`modules/aitools/toolhttp` 單向投影至既有 `transport/http` 工廠，`transport/http/endpoints.go` 零修改。
3. **持久化審批與三方言 RLS 隔離**：`ApprovalService` 管理純領域審批狀態機並於 UOW 內寫入稽核；`modules/aitools/database`（`4950001_aitools_approvals.sql`）、`modules/aiagent/database`（`4950002_aiagent.sql`）與 `modules/aiworkspace/database`（`4950003_aiworkspace.sql`）皆提供 PostgreSQL（`ENABLE`／`FORCE RLS`）、MySQL 8.4 與 SQLite 遷移，且禁用 SQL 牆鐘函式（`NOW()`／`CURRENT_TIMESTAMP`）。
4. **單一安裝、單次登入、多組織 MCP**：`modules/mcp` 以 `ScopeModeMultiOrg` 為預設模式，讓使用者僅安裝單一 MCP 端點、完成一次 OIDC 登入，即可自動操作 1→N 個具異質權限的組織（有效權限 = OAuth Scopes ∩ 即時 panGOlin 組織權限）。支援 HTTP header、`mcp _meta` 與 `_pangolin_scope` 三種提示並嚴格拒絕衝突；`oidcserver.ProtectMCP` 附加 `grant_id` 與 `CheckMCPGrant`，經 `mcp.TokenBridge` 進入 `security/identity.Pipeline`，不改動既有 `security/identity.KeyDelegation`。外部 MCP Client 實作 SSRF DNS 固定／redirect 阻擋、Stdio 白名單與程序樹清理、以及 Schema 漂移拒絕。
5. **零持有 UOW Agent Runtime 與 SSE 邊界**：`aiagent.Runner` 在模型 I/O 前強制 `assertNoActiveUOW`（違者回 `uow.ErrBusy`），設步數／呼叫數／token／輸出上限；遇審批回傳 `WaitingForApproval` 後釋放連線並支援 `Resume`，且透過 `ContextMatches` 確保撤權與跨範圍安全。`modules/aiagent/http` 與 `mcp.StreamableHTTPHandler` 透過 `http.ResponseController` 清除宿主 write deadline；SSE 端點依 ADR24 §7 掛載於通用 `SecurityHeaders` 之外。
6. **Hard Ceiling 優先的 Workspace 策略與引用式憑證**：`modules/aiworkspace` 使用不可變 SemVer `TemplateRegistry` 與僅接受 `keyring://`／`env://`／`vault://` 的引用式 `MCPConnection`。`PolicyResolver` 以單次批次查詢計算策略，硬上限順序固定為 `platform/features (Ceiling: true) > locked platform/settings (IsLocked) > 程式碼安全上限 > Workspace > Current Scope > Parent Enterprise > Tenant > Global > 未鎖定預設`。

## 回退

- 停用或移除 `modules/ai*`／`modules/mcp` 掛載即可，不影響核心 HTTP／UOW／Identity 行為；若已套用 `4950001`–`4950003` 資料表，依框架前進修復慣例保留表結構或由獨立維護流程評估清理。
