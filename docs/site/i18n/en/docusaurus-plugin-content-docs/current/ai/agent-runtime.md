---
title: AI Agent Runtime & SSE Streaming (modules/aiagent)
sidebar_label: AI Agent Runtime & SSE
description: Zero-active-UOW multi-turn agent loop, approval pause and resume, revocation-safe context snapshots, three-database persistence, and SSE HTTP handlers.
---

:::tip[New in v0.9.0]
`0.9.0-dev` adds `modules/aiagent`, `modules/aiagent/database` (migration `4950002_aiagent.sql`), and `modules/aiagent/http` (SSE adapter). Core `modules/aiagent` never imports `transport/http`.
:::

## 1. Zero-Active-UOW & Bounded Multi-Turn Execution

`aiagent.Runner` enforces `assertNoActiveUOW` before invoking models: if the caller context already holds an active database transaction, it immediately returns `uow.ErrBusy`. External model I/O **never holds a database transaction or connection**; state reads and writes execute inside short-lived UOW scopes.

Built-in execution bounds (safe defaults when unset):

| Field | Default | Purpose |
|---|---|---|
| `MaxSteps` | `12` | Maximum reasoning steps per run |
| `MaxToolCalls` | `24` | Maximum total tool invocations per run |
| `MaxTokenBudget` | `200000` | Cumulative token ceiling |
| `MaxToolOutputBytes` | `65536` | Truncation ceiling per tool output sent back to the model |

## 2. Human-in-the-Loop Approvals & Revocation-Safe Snapshots

1. **`Runner.Start`**: Runs the turn loop; when a tool returns `aitools.ErrApprovalRequired`, the run persists as `WaitingForApproval` and closes the stream without blocking goroutines or database transactions.
2. **Human decision**: An authorized reviewer invokes `aitools.ApprovalService.Decide`.
3. **`Runner.Resume`**: Re-checks `RunID`, `ApprovalID`, and live permissions before continuing execution.
4. **Compaction & snapshot safety**: `Runner.Compact` compacts long histories via `ai.Compactor`. `ContextMatches` validates that stored provider context snapshots still match the active binding boundary before reuse after revocation or scope changes.

## 3. Persistence & SSE HTTP Adapter

- **`modules/aiagent/database`**: Migration `4950002_aiagent.sql` creates 5 `ScopeAware` tables for PostgreSQL (`ENABLE` / `FORCE RLS`), MySQL 8.4, and SQLite. Setting `RequireDurable: true` rejects in-memory stores.
- **`modules/aiagent/http`**: Exposes `StreamHandler` and `ResumeHandler`, clearing host write deadlines through `http.ResponseController` and validating required fields (`conversation_id`, `message`, `run_id`, `approval_id`) before opening SSE (`422 VALIDATION_FAILED`). Per [HTTP Middleware & DI Binding](../security/http-middleware.md) (ADR24 section 7), mount SSE routes outside generic `SecurityHeaders` middleware.

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	agenthttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func NewAgentHandlers(
	gen ai.Generator,
	convs aiagent.ConversationStore,
	runs aiagent.RunStore,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	mgr uow.UnitOfWorkManager,
	authz policy.Authorizer,
	authenticate func(context.Context, string) (context.Context, error),
	resolveTenant func(context.Context, *http.Request) (context.Context, error),
	resolveScope func(context.Context, *http.Request) (context.Context, error),
) (stream http.Handler, resume http.Handler, err error) {
	runner, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator:      gen,
		Conversations:  convs,
		Runs:           runs,
		Catalog:        cat,
		Executor:       exec,
		Manager:        mgr,
		Authorizer:     authz,
		RequireDurable: true,
	})
	if err != nil {
		return nil, nil, err
	}
	cfg := agenthttp.HandlerConfig{
		Runner:        runner,
		Permission:    "aiworkspace.use",
		Authenticate:  authenticate,
		ResolveTenant: resolveTenant,
		ResolveScope:  resolveScope,
		Authorize:     func(ctx context.Context, perm string) error { return authz.Authorize(ctx, perm) },
	}
	stream, err = agenthttp.StreamHandler(cfg)
	if err != nil {
		return nil, nil, err
	}
	resume, err = agenthttp.ResumeHandler(cfg)
	if err != nil {
		return nil, nil, err
	}
	return stream, resume, nil
}
```

## Next Steps

- [AI Model Abstraction & Tool Governance](overview-and-tools.md)
- [AI Workspaces, Policy Resolution & Governance](workspaces-and-policies.md)
- [HTTP Middleware & DI Binding](../security/http-middleware.md)
