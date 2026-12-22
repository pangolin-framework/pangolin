---
title: AI Model Abstraction & Tool Governance (ai / aitools)
sidebar_label: AI Models & Tools
description: Provider-neutral structured decisions with modules/ai, Operation-First tool catalogs, approvals, and unidirectional HTTP projection with modules/aitools.
---

:::tip[New in v0.9.0]
`0.9.0-dev` adds the optional `internal/jsonschema`, `modules/ai`, and `modules/aitools` packages (including `schema`, `toolhttp`, and `database`), plus the optional nested Go sub-module `modules/ai/openai` (no published `go get` tag yet). The root `go.mod` adds **zero third-party dependencies** and leaves `transport/http/endpoints.go` untouched.
:::

## 1. Four-Tier Incremental Adoption & Isolation

panGOlin separates AI and tool governance into four independent adoption profiles so unused layers never pull extra SDKs or tables into your binary:

| Profile | Modules Added | Use Case |
|---|---|---|
| `zero-ai` | None | Existing multi-tenant monoliths stay completely unchanged |
| `decision-only` | `modules/ai` (optional `modules/ai/openai`) | Strict typed structured decisions inside business workflows |
| `tools-mcp-only` | `modules/aitools` (optional `modules/mcp`) | Operation-First tool catalog exposed over MCP with no agent loop |
| `full-agent` | `modules/aiagent` + `modules/aiworkspace` | Multi-turn agent loop, SSE streaming, approval resume, and scoped policy governance |

Unidirectional dependencies across all AI and MCP packages are enforced by the `AI_MODULE_ISOLATION` rule in `tools/archguard` (see [ArchGuard & Anti-Patterns](../reference/archguard-and-anti-patterns.md)).

## 2. `modules/ai`: Small Capability Interfaces & Strict Decisions

`modules/ai` defines provider-neutral IR types (`Message`, `ContentPart`, `ToolCall`, `ToolResult`) and four focused capability interfaces: `Generator`, `Streamer`, `StructuredGenerator`, and `Compactor`. The optional `modules/ai/openai` sub-module implements all four via the OpenAI Responses API without leaking any SDK type past its package boundary.

`ai.NewDecisionSchema[T]` compiles strict JSON Schema at startup (rejecting `any`, `map`, cyclic graphs, and opaque types). `ai.Decide[T]` returns explicit errors (`ErrRefusal`, `ErrTruncated`, `ErrIncomplete`, `ErrSchemaMismatch`) on refusal, truncation, incomplete output, or schema mismatch so a zero-value `T` is never treated as a valid decision.

## 3. `modules/aitools`: Operation-First Catalog, Approvals & HTTP Projection

A single `QueryDef[In, Out]` or `CommandDef[In, Out]` serves Agents, MCP, and HTTP simultaneously:

- **Sealed `Catalog`**: Register definitions in a `Registry` and call `Seal()` to freeze an immutable snapshot with schema hashes, permission codes, and verified `IdempotencyOp` mappings.
- **Dual execution modes**: `ExecutionManaged` runs through `application.Runner` with a framework-managed UOW; `ExecutionSelfManaged` lets existing use cases control their own transaction and idempotency boundary.
- **Unidirectional HTTP projection (`modules/aitools/toolhttp`)**: `QueryHandler` and `CommandHandler` project `ExecutionManaged` definitions onto existing `transport/http` factories without modifying `transport/http/endpoints.go`.
- **Durable human approvals**: `ApprovalService` drives the `Pending -> Approved/Rejected/Cancelled -> Executing -> Succeeded/Failed/Unknown` state machine. `modules/aitools/database` ships `4950001_aitools_approvals.sql` for PostgreSQL (`ENABLE` / `FORCE RLS`), MySQL 8.4, and SQLite. Setting `RequireDurableApprovals: true` rejects in-memory stores.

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

## Next Steps

- [Multi-Org Single-Install MCP Server & Client](mcp.md)
- [AI Agent Runtime & SSE Streaming](agent-runtime.md)
- [AI Workspaces, Policy Resolution & Governance](workspaces-and-policies.md)
