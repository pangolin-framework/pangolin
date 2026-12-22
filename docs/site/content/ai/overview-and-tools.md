---
title: AI 模型抽象與工具治理（ai / aitools）
sidebar_label: AI 模型與工具治理
description: 使用 Provider 中立的 modules/ai 結構化決策與 Operation-First modules/aitools 工具註冊、密封目錄、審批流程與 HTTP 單向投影。
---

:::tip[New in v0.9.0]
`0.9.0-dev` 新增純選配的 `internal/jsonschema`、`modules/ai`、`modules/aitools`（含 `schema`、`toolhttp`、`database`），以及獨立嵌套 Go 子模組 `modules/ai/openai`（目前尚無可供 `go get` 的正式發行 tag）。根模組 `go.mod` **零新增第三方相依**，亦不修改 `transport/http/endpoints.go`。
:::

## 1. 四層漸進採用與隔離邊界

panGOlin 將 AI 與工具能力拆成彼此獨立的四層採用檔位，未啟用的能力不會把額外 SDK 或資料表帶進你的應用：

| 採用檔位 | 引入模組 | 適用情境 |
|---|---|---|
| `zero-ai` | 無 | 既有多租戶單體應用完全不受影響 |
| `decision-only` | `modules/ai`（選配 `modules/ai/openai`） | 在業務流程內執行嚴格型別化結構決策（分類、摘要、風險評分） |
| `tools-mcp-only` | `modules/aitools`（選配 `modules/mcp`） | 註冊 Operation-First 工具並暴露給外部 MCP Client，不需對話 Runtime |
| `full-agent` | `modules/aiagent` + `modules/aiworkspace` | 多輪 Agent 迴圈、SSE 串流、人機審批續跑與租戶／組織策略治理 |

所有 AI／MCP 套件之間的單向依賴由 `tools/archguard` 的 `AI_MODULE_ISOLATION` 規則強制把關（詳見 [架構護欄與反模式](../reference/archguard-and-anti-patterns.md)）。

## 2. `modules/ai`：能力介面與嚴格結構決策

`modules/ai` 定義 Provider 中立的訊息 IR（`Message`、`ContentPart`、`ToolCall`、`ToolResult`）與四個小型能力介面：`Generator`、`Streamer`、`StructuredGenerator`、`Compactor`。選用子模組 `modules/ai/openai` 以 OpenAI Responses API 實作這四個介面，且不讓任何 SDK 型別外洩至公開邊界。

透過 `ai.NewDecisionSchema[T]` 在啟動期編譯嚴格 JSON Schema（直接拒絕 `any`、`map`、循環參照等不支援型別），再以 `ai.Decide[T]` 執行決策。遇拒答、截斷、未完成或 Schema 不符時，明確回傳 `ErrRefusal`、`ErrTruncated`、`ErrIncomplete`、`ErrSchemaMismatch`，絕不把零值 `T` 當成合法決策。

## 3. `modules/aitools`：Operation-First 工具目錄、審批與 HTTP 投影

同一份 `QueryDef[In, Out]` 或 `CommandDef[In, Out]` 定義可同時供 Agent、MCP 與 HTTP 使用：

- **密封目錄（`Catalog`）**：以 `Registry` 註冊後呼叫 `Seal()`，凍結不可變快照、Schema Hash、權限碼與 `IdempotencyOp` 對應。
- **雙執行模式**：`ExecutionManaged` 由 `Executor` 透過 `application.Runner` 管理外層 UOW；`ExecutionSelfManaged` 讓既有用例自行管理交易與冪等邊界。
- **單向 HTTP 投影（`modules/aitools/toolhttp`）**：`QueryHandler` 與 `CommandHandler` 將 `ExecutionManaged` 定義轉接為既有 `transport/http` Endpoint，無需更動核心 `transport/http/endpoints.go`。
- **持久化人機審批**：`ApprovalService` 管理 `Pending → Approved/Rejected/Cancelled → Executing → Succeeded/Failed/Unknown` 狀態機；`modules/aitools/database` 提供三資料庫遷移 `4950001_aitools_approvals.sql`（PostgreSQL 啟用 `ENABLE` / `FORCE RLS`、MySQL 8.4 與 SQLite）。啟用 `RequireDurableApprovals: true` 時，系統拒絕記憶體型 Store。

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type RiskDecision struct {
	Category string `json:"category" jsonschema:"required,minLength=1"`
	Summary  string `json:"summary" jsonschema:"required"`
}

type SearchDocsInput struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}

type SearchDocsOutput struct {
	Items []string `json:"items"`
}

func ClassifyTicket(ctx context.Context, gen ai.StructuredGenerator, text string) (RiskDecision, error) {
	schema, err := ai.NewDecisionSchema[RiskDecision]("risk_decision", "Classify an incoming support ticket.")
	if err != nil {
		return RiskDecision{}, err
	}
	res, err := ai.Decide(ctx, gen, schema, ai.DecisionRequest{
		Model:        "gpt-4.1-mini",
		Instructions: "Return a concise risk category and summary.",
		Messages:     []ai.Message{ai.TextMessage(ai.RoleUser, text)},
	})
	if err != nil {
		return RiskDecision{}, err
	}
	return res.Value, nil
}

func RegisterSearchTool(ep *pghttp.Endpoints) (*aitools.Catalog, http.Handler, error) {
	def := aitools.QueryDef[SearchDocsInput, SearchDocsOutput]{
		Name:              "docs.search",
		Version:           "1.0.0",
		Description:       "Search authorized documents inside the current scope.",
		Permission:        "docs.read",
		AllowedScopeKinds: []string{"tenant", "org.organization"},
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskReadOnly,
		Exposure:          aitools.ExposeAgent | aitools.ExposeMCP,
		Handler: func(_ context.Context, in SearchDocsInput) (SearchDocsOutput, error) {
			return SearchDocsOutput{Items: []string{in.Keyword}}, nil
		},
	}
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, def); err != nil {
		return nil, nil, err
	}
	cat, err := reg.Seal()
	if err != nil {
		return nil, nil, err
	}
	handler, err := toolhttp.QueryHandler(ep, def, func(_ context.Context, in pghttp.QueryInput) (SearchDocsInput, error) {
		return SearchDocsInput{Keyword: in.Request.URL.Query().Get("q")}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return cat, handler, nil
}
```

## 下一步

- [多組織單一安裝 MCP 伺服器與客戶端](mcp.md)
- [AI Agent Runtime 與 SSE 串流](agent-runtime.md)
- [AI Workspace、策略解析與治理](workspaces-and-policies.md)
