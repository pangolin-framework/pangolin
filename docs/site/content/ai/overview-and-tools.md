---
title: 結構化決策與工具治理（ai / aitools）
sidebar_label: AI 模型與工具治理
description: 從客服工單分類與文件搜尋／核准實例出發，學會用 modules/ai 做強型別決策，再把 Query/Command 寫一次並投影到 HTTP、Agent、MCP 與持久化審批流程。
---

> **你在架構中的位置**　業務流程／API → **`modules/ai`（選配 `modules/ai/openai`）** 與 **`modules/aitools`（`schema`、`toolhttp`、`database`）**
>
> **前置閱讀**　[AI、工具與 MCP 總覽](index.md) · [工作單元（UOW）](../data/unit-of-work.md) · [權限與授權](../security/authorization.mdx)

:::tip[New in v0.9.0]
`modules/ai`、`modules/aitools`、`internal/jsonschema` 位於根模組（零新增第三方套件）；`modules/ai/openai` 為獨立嵌套 Go 子模組（安裝指令：`go get github.com/pangolin-framework/pangolin/modules/ai/openai@v0.10.0`）。核心 `transport/http/endpoints.go` 零修改。
:::

假設你的客服系統已經能收工單，現在有兩個實際需求：

1. **在後端直接請 LLM 分類風險**：希望輸出保證是合法的 Go struct，遇到拒答、截斷或格式跑掉時**明確回傳錯誤**，而不是默默給你一個空 struct。
2. **讓 HTTP API、AI Agent 與 MCP 共用同一組業務操作**：搜尋文件、刪除或核准退款只要寫一次，權限檢查、輸入驗證、UOW 交易、冪等鍵與高風險人工審批全部一次套用。

```text
                       ┌──────────────────► HTTP API   (toolhttp.QueryHandler / CommandHandler)
  單一 QueryDef /      │
  CommandDef 定義  ──► Registry.Seal() ───► AI Agent   (modules/aiagent)
                       │
                       └──────────────────► MCP Server (modules/mcp)
```

---

## 第一部分：用 `modules/ai` 做強型別結構化決策

### 步驟 1　接入 `modules/ai/openai`（不需要 OpenAI 時可略過）

開發期間先用 `go work` 加入嵌套子模組（若已有 `go.work` 請改用 `go work use`）：

```sh
go work init . ../pangolin ../pangolin/modules/ai/openai
```

用 `keyring.NewSecretBytes` 包裝 API Key（防止誤印進 log 或 JSON），建立 `openai.Client`。它同時實作 `ai.Generator`、`ai.Streamer`、`ai.StructuredGenerator` 與 `ai.Compactor`，且不讓任何 OpenAI SDK 型別外洩：

```go title="openai_client.go"
package example

import (
	"os"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai/openai"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func NewOpenAIClient(clk clock.Clock) (*openai.Client, error) {
	return openai.New(openai.Config{
		APIKey:       keyring.NewSecretBytes([]byte(os.Getenv("OPENAI_API_KEY"))),
		DefaultModel: "gpt-4.1-mini",
		Timeout:      30 * time.Second,
		Clock:        clk,
	})
}
```

### 步驟 2　啟動期編譯 Schema，執行 `ai.Decide[T]`

`ai.NewDecisionSchema[T]` 會在啟動期檢查 struct 標籤並編譯嚴格 JSON Schema——遇到 `any`、`map` 或循環型別會立刻失敗，不會等到線上呼叫才炸掉。

```go title="classify_ticket.go"
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/ai"
)

type RiskDecision struct {
	Category string `json:"category" jsonschema:"required,minLength=1"`
	Summary  string `json:"summary" jsonschema:"required"`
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
```

發生異常時可直接用 `errors.Is` 區分原因：

| 錯誤 | 代表意義 | 建議處理 |
|---|---|---|
| `ai.ErrRefusal` | 模型主動拒答 | 走人工分派或預設安全回應 |
| `ai.ErrTruncated` | 達到 token 上限被截斷 | 調高 `MaxOutputTokens` 或精簡輸入 |
| `ai.ErrIncomplete` | 回應狀態非完整結束 | 記錄並視情況重試 |
| `ai.ErrSchemaMismatch` | 輸出不符合嚴格 JSON Schema | 拒收該筆結果，不可當成零值 struct 繼續跑 |

---

## 第二部分：用 `modules/aitools` 註冊工具並接上人工審批

### 步驟 3　定義一次 Query / Command，投影給 HTTP 與密封目錄

先決定每個工具的**執行模式**（`ExecutionMode`）：

| 模式 | UOW 與冪等由誰管理 | 什麼時候選它 |
|---|---|---|
| `ExecutionManaged` | 由 `aitools.Executor`（透過 `application.Runner`）統一管理 | 新開發的查詢／寫入，希望同時投影給 HTTP、Agent 與 MCP |
| `ExecutionSelfManaged` | 由你原本的 Use Case 自己開交易與處理冪等 | 既有業務函式已經包好自己的交易邊界，不想外層再包一層 UOW |

下例同時註冊一支唯讀查詢（`docs.search`）與一支高風險寫入（`refund.issue`），密封成不可變 `Catalog` 後直接投影出 HTTP `Handler`：

```go title="register_tools.go"
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type SearchDocsInput struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}

type SearchDocsOutput struct {
	Items []string `json:"items"`
}

type IssueRefundInput struct {
	OrderID string `json:"order_id" jsonschema:"required,minLength=1"`
	Amount  int64  `json:"amount" jsonschema:"required,minimum=1"`
}

type IssueRefundOutput struct {
	RefundID string `json:"refund_id"`
}

func RegisterToolsAndHTTP(ep *pghttp.Endpoints) (*aitools.Catalog, http.Handler, http.Handler, error) {
	searchDef := aitools.QueryDef[SearchDocsInput, SearchDocsOutput]{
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

	refundDef := aitools.CommandDef[IssueRefundInput, IssueRefundOutput]{
		Name:              "refund.issue",
		Version:           "1.0.0",
		Description:       "Issue a refund for an order (always requires human approval).",
		Permission:        "refund.issue",
		IdempotencyOp:     "refund.issue",
		AllowedScopeKinds: []string{"org.organization"},
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskHighWrite,
		AllowAutoApprove:  false,
		Exposure:          aitools.ExposeAgent | aitools.ExposeMCP,
		Handler: func(_ context.Context, in IssueRefundInput) (IssueRefundOutput, error) {
			return IssueRefundOutput{RefundID: "rf-" + in.OrderID}, nil
		},
	}

	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, searchDef); err != nil {
		return nil, nil, nil, err
	}
	if err := aitools.RegisterCommand(reg, refundDef); err != nil {
		return nil, nil, nil, err
	}
	cat, err := reg.Seal()
	if err != nil {
		return nil, nil, nil, err
	}

	searchHTTP, err := toolhttp.QueryHandler(ep, searchDef, func(_ context.Context, in pghttp.QueryInput) (SearchDocsInput, error) {
		return SearchDocsInput{Keyword: in.Request.URL.Query().Get("q")}, nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	refundHTTP, err := toolhttp.CommandHandler(ep, refundDef)
	if err != nil {
		return nil, nil, nil, err
	}
	return cat, searchHTTP, refundHTTP, nil
}
```

### 步驟 4　執行遷移 `4950001` 並接上持久化審批

`refund.issue` 標記為 `AllowAutoApprove: false`，因此 Agent 或 MCP 呼叫它時不會直接動資料庫，而是建立審批單並回傳 `*aitools.ApprovalRequiredError`（含 `ApprovalID`）：

```text
  Agent / MCP 呼叫 refund.issue
              │
              ▼
         [ Pending ] ── 拒絕 (Reject) / 取消 (Cancel) / 逾時 (Expire)
              │
        審批者核准 (Approve)
              ▼
         [ Approved ] ── 認領執行 ──► [ Executing ] ──► [ Succeeded ] / [ Failed ]
                                              │
                                    提交結果不明時
                                              ▼
                                         [ Unknown ] ──► 人工對帳 (ReconcileUnknown)
```

在部署遷移清單加入 `aitoolsdb.MigrationsFor(d.Engine)`（PostgreSQL 會自動啟用 `ENABLE` / `FORCE RLS`，並同時提供 MySQL 8.4 與 SQLite 版本），再組裝 `Executor` 與 `ApprovalService`：

```go title="approvals.go"
package example

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	aitoolsdb "github.com/pangolin-framework/pangolin/modules/aitools/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func MigrateApprovals(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"aitools": aitoolsdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4950001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "aitools", Directory: "aitools"},
	})
}

func WireExecutorAndApprovals(
	db *sql.DB,
	d database.Dialect,
	cat *aitools.Catalog,
	runner *application.Runner,
	mgr uow.UnitOfWorkManager,
	authz policy.Authorizer,
	auditor aitools.Auditor,
	clk clock.Clock,
) (*aitools.Executor, *aitools.ApprovalService, error) {
	store, err := aitoolsdb.NewStore(db, d)
	if err != nil {
		return nil, nil, err
	}
	exec, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog:                 cat,
		Runner:                  runner,
		Manager:                 mgr,
		Authorizer:              authz,
		ApprovalStore:           store,
		Audit:                   auditor,
		Clock:                   clk,
		RequireDurableApprovals: true,
	})
	if err != nil {
		return nil, nil, err
	}
	approvals, err := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager:    mgr,
		Store:      store,
		Authorizer: authz,
		Audit:      auditor,
		Clock:      clk,
	})
	if err != nil {
		return nil, nil, err
	}
	return exec, approvals, nil
}

func ApproveRequest(ctx context.Context, svc *aitools.ApprovalService, approvalID string, revision int64) (aitools.ApprovalRecord, error) {
	return svc.Decide(ctx, approvalID, revision, aitools.EventApprove, "approved after review")
}
```

## 常見問題

| 現象 | 原因與處理方式 |
|---|---|
| 啟動回傳 `AITOOLS_DURABLE_STORE_REQUIRED` | 設定了 `RequireDurableApprovals: true` 卻傳入 `NewMemoryApprovalStore()`；正式環境請改用 `aitoolsdb.NewStore(db, d)` |
| 呼叫工具回傳 `APPROVAL_REQUIRED` | 並非錯誤，代表寫入已被暫停。保存 `ApprovalID`，待具 `aitools.approval.decide` 權限的審批者呼叫 `ApprovalService.Decide` 後再恢復執行 |
| `NewDecisionSchema` 或 `RegisterQuery` 失敗 | 檢查輸入／輸出 struct 是否含 `any`、`map` 或循環指標；嚴格 JSON Schema 要求明確具名欄位 |
| `Seal()` 抱怨 `idempotency_op` 不符 | `CommandDef.IdempotencyOp` 預設須等於 `Permission`；若刻意不同，請在 `reg.Seal(aitools.WithIdempotencyOpMapping(...))` 明確宣告 |

## 下一步

- **[多組織單一安裝 MCP 伺服器與客戶端](mcp.md)**：把這份 `Catalog` 暴露給 Cursor／Claude，讓使用者一次登入就操作所有授權組織。
- **[AI Agent Runtime 與 SSE 串流](agent-runtime.md)**：讓內嵌多輪對話助理自動呼叫工具並在審批處暫停續跑。
- **[AI Workspace 與策略治理](workspaces-and-policies.md)**：加上租戶／組織層的工具開關與硬上限鎖定。
