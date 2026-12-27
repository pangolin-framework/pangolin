---
title: Structured Decisions & Tool Governance (ai / aitools)
sidebar_label: AI Models & Tools
description: Walk through ticket classification and document search/refund approval examples to run typed LLM decisions with modules/ai and share one Query/Command across HTTP, Agents, MCP, and durable approvals.
---

> **Where you are**　Business workflows / API → **`modules/ai` (optional `modules/ai/openai`)** and **`modules/aitools` (`schema`, `toolhttp`, `database`)**
>
> **Prerequisites**　[AI, Tools & MCP Overview](index.md) · [Unit of Work](../data/unit-of-work.md) · [Authorization](../security/authorization.mdx)

:::tip[New in v0.9.0]
`modules/ai`, `modules/aitools`, and `internal/jsonschema` live in the root module (zero new third-party packages). `modules/ai/openai` is an optional nested Go sub-module (`go get github.com/pangolin-framework/pangolin/modules/ai/openai@v0.10.0`). Core `transport/http/endpoints.go` stays completely unchanged.
:::

Suppose your support system already handles incoming tickets and you now have two concrete goals:

1. **Ask an LLM to classify ticket risk from backend Go code**: You want a guaranteed typed Go struct, and on refusals, truncation, or bad JSON you want an **explicit error** instead of silently receiving a zero struct.
2. **Share one business operation across HTTP API, AI Agents, and MCP**: Define search or refund actions once so input validation, authorization, UOW transactions, idempotency keys, and high-risk human approvals apply uniformly everywhere.

```text
                       ┌──────────────────► HTTP API   (toolhttp.QueryHandler / CommandHandler)
  Single QueryDef /    │
  CommandDef       ──► Registry.Seal() ───► AI Agent   (modules/aiagent)
                       │
                       └──────────────────► MCP Server (modules/mcp)
```

---

## Part A: Strict Structured Decisions with `modules/ai`

### Step 1: Connect `modules/ai/openai` (skip if using another provider)

During local development, add the nested sub-module to your app's `go.work` (use `go work use` if a `go.work` already exists):

```sh
go work init . ../pangolin ../pangolin/modules/ai/openai
```

Wrap your API key in `keyring.NewSecretBytes` so it cannot leak into logs or JSON, then construct `openai.Client`. It implements `ai.Generator`, `ai.Streamer`, `ai.StructuredGenerator`, and `ai.Compactor` without exposing any OpenAI SDK types:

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

### Step 2: Compile the schema at startup and call `ai.Decide[T]`

`ai.NewDecisionSchema[T]` validates struct tags and compiles a strict JSON Schema at startup—unsupported types like `any`, `map`, or cyclic pointers fail immediately rather than in production.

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

Use `errors.Is` to distinguish failure modes cleanly:

| Error | Meaning | Recommended Handling |
|---|---|---|
| `ai.ErrRefusal` | Model refused the prompt | Route to human triage or safe fallback |
| `ai.ErrTruncated` | Hit output token ceiling | Raise `MaxOutputTokens` or trim input |
| `ai.ErrIncomplete` | Response ended abnormally | Log and retry if appropriate |
| `ai.ErrSchemaMismatch` | Output violated strict JSON Schema | Reject the output; never treat zero `T` as valid |

---

## Part B: Operation-First Tools & Human Approvals with `modules/aitools`

### Step 3: Define each Query/Command once and project to HTTP + sealed `Catalog`

Choose an **`ExecutionMode`** per tool:

| Mode | Who Owns UOW & Idempotency | When to Use |
|---|---|---|
| `ExecutionManaged` | `aitools.Executor` (via `application.Runner`) | New operations shared across HTTP, Agent, and MCP |
| `ExecutionSelfManaged` | Your existing use case | Existing functions that already manage their own transaction boundary |

This example registers a read-only query (`docs.search`) and a high-risk write (`refund.issue`), seals them into an immutable `Catalog`, and projects both onto HTTP handlers:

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

### Step 4: Apply migration `4950001` and wire durable approvals

Because `refund.issue` sets `AllowAutoApprove: false`, invoking it from an Agent or MCP creates a durable approval record and returns `*aitools.ApprovalRequiredError` (with `ApprovalID`) instead of mutating data:

```text
  Agent / MCP calls refund.issue
              │
              ▼
         [ Pending ] ── Reject / Cancel / Expire
              │
        Reviewer Approves
              ▼
         [ Approved ] ── Claim & Run ──► [ Executing ] ──► [ Succeeded ] / [ Failed ]
                                              │
                                    Commit result unknown
                                              ▼
                                         [ Unknown ] ──► ReconcileUnknown
```

Add `aitoolsdb.MigrationsFor(d.Engine)` to your migration list (PostgreSQL enables `ENABLE` / `FORCE RLS`, with MySQL 8.4 and SQLite dialects included), then wire `Executor` and `ApprovalService`:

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

## Troubleshooting

| Symptom | Check & Fix |
|---|---|
| `AITOOLS_DURABLE_STORE_REQUIRED` at startup | `RequireDurableApprovals: true` rejects `NewMemoryApprovalStore()`; pass `aitoolsdb.NewStore(db, d)` in production |
| Tool call returns `APPROVAL_REQUIRED` | Expected pause for high-risk writes. Save `ApprovalID`, have a reviewer with `aitools.approval.decide` call `ApprovalService.Decide`, then resume |
| `NewDecisionSchema` or `RegisterQuery` fails | Remove `any`, `map`, or cyclic pointers from input/output structs; strict JSON Schema requires explicit named fields |
| `Seal()` rejects `idempotency_op` mismatch | By default `IdempotencyOp` must equal `Permission`; pass `aitools.WithIdempotencyOpMapping(...)` when they intentionally differ |

## Next Steps

- **[Multi-Org Single-Install MCP Server & Client](mcp.md)**: Expose this `Catalog` to Cursor/Claude with one install and one login across all authorized organizations.
- **[AI Agent Runtime & SSE Streaming](agent-runtime.md)**: Let an embedded assistant call these tools and pause/resume cleanly around approvals.
- **[AI Workspaces & Policies](workspaces-and-policies.md)**: Layer tenant/org toggles and immutable hard ceilings over your tools.
