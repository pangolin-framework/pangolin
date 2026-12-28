---
title: AI Agent Runtime & SSE Streaming (modules/aiagent)
sidebar_label: AI Agent Runtime & SSE
description: Sequence diagram, compilable wiring code, and real SSE wire frames for a zero-active-UOW multi-turn assistant with approval pause/resume, compaction, and revocation-safe snapshots.
---

> **Where you are**　Browser (SSE) → **`modules/aiagent/http`** → **`modules/aiagent.Runner`** → `modules/ai` + `modules/aitools` (persisted via **`modules/aiagent/database`**)
>
> **Prerequisites**　[AI Models & Tools](overview-and-tools.md) · [Unit of Work](../data/unit-of-work.md) · [HTTP Middleware & DI Binding](../security/http-middleware.md)

:::tip[New in v0.9.0]
Core `modules/aiagent` never imports `transport/http`. SSE HTTP handlers live in `modules/aiagent/http`, and three-database storage lives in `modules/aiagent/database` (migration `4950002_aiagent.sql`).
:::

Suppose you are embedding a chat assistant that streams tokens over SSE, calls tools, and occasionally initiates high-risk refunds. The #1 trap is **wrapping a 10-30 second LLM call inside a database transaction**, exhausting your pool in seconds.

`aiagent.Runner` enforces **zero active UOW before model I/O** (returning `uow.ErrBusy` if wrapped in an outer transaction) and releases the stream cleanly whenever human approval is required:

```text
  Browser                 aiagent/http                 aiagent.Runner              DB / aitools
   │  POST /agent/stream        │                             │                          │
   ├───────────────────────────►│  Auth/Scope/JSON check(422) │                          │
   │                            ├────────────────────────────►│  assertNoActiveUOW()     │
   │◄─── event: run_started ────┤                             │  (zero DB conn held)     │
   │◄─── event: text_delta ─────┤                             ├── short UOW save ───────►│
   │◄─── event: tool_selected ──┤                             ├── call refund.issue ────►│
   │◄─── event: waiting_approval┤ (approval_id, close stream) │◄─ APPROVAL_REQUIRED ─────┤
   │                            │                             │                          │
   │     (Reviewer calls ApprovalService.Decide(..., EventApprove, ...) out-of-band)     │
   │                            │                             │                          │
   │  POST /agent/resume        │                             │                          │
   ├───────────────────────────►├────────────────────────────►│  Re-check auth & snapshot│
   │◄─── event: run_resumed ────┤                             ├── commit result & reply ►│
   │◄─── event: run_completed ──┤                             │                          │
```

---

## Step 1: Apply Migration `4950002` & Create the Three-Layer Store

`4950002_aiagent.sql` creates 5 `ScopeAware` tables (PostgreSQL `ENABLE` / `FORCE RLS`, MySQL 8.4, and SQLite). One `aiagentdb.Store` exposes `ConversationStore()`, `RunStore()`, and `ContextStore()`:

```go title="agent_store.go"
package example

import (
	"context"
	"database/sql"
	"io/fs"

	aiagentdb "github.com/pangolin-framework/pangolin/modules/aiagent/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
)

func MigrateAgent(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"aiagent": aiagentdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4950002, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "aiagent", Directory: "aiagent"},
	})
}

func OpenAgentStore(db *sql.DB, d database.Dialect) (*aiagentdb.Store, error) {
	return aiagentdb.NewStore(db, d)
}
```

## Step 2: Wire `Runner` & Mount SSE Handlers

`Runner` enforces four default safety ceilings to prevent runaway loops or token spikes:

| Field | Default | Protection |
|---|---|---|
| `MaxSteps` | `12` | Max reasoning steps per run |
| `MaxToolCalls` | `24` | Max total tool calls per run |
| `MaxTokenBudget` | `200000` | Cumulative token ceiling |
| `MaxToolOutputBytes` | `65536` | Per-tool output truncation ceiling |

Mount `StreamHandler` and `ResumeHandler` **outside** generic `SecurityHeaders` middleware (per ADR24 section 7):

```go title="agent_handlers.go"
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	aiagentdb "github.com/pangolin-framework/pangolin/modules/aiagent/database"
	agenthttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func NewAgentHandlers(
	gen ai.Generator,
	store *aiagentdb.Store,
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
		Conversations:  store.ConversationStore(),
		Runs:           store.RunStore(),
		ContextStore:   store.ContextStore(),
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

## Step 3: HTTP Request & SSE Event Wire Format

### Start a run: `POST /agent/stream`

```json
{
  "conversation_id": "conv-01",
  "workspace_id": "support-bot",
  "message": "Look up order ORD-1001 and issue a 500 refund."
}
```

The server responds with `Content-Type: text/event-stream`. Every frame includes a sequential `id` and an `owner` tag (pair with `aiagent.FilterEventsByOwner` so delayed streams from Org A never bleed into Org B):

```text
id: 1
event: run_started
data: {"run_id":"run-01","conversation_id":"conv-01","owner":{"tenant_id":"t1","kind":"org.organization","id":"org-a"},"seq":1,"kind":"run_started","at":"2026-12-23T00:00:00Z"}

id: 2
event: tool_selected
data: {"run_id":"run-01","conversation_id":"conv-01","seq":2,"kind":"tool_selected","tool_name":"refund.issue","call_id":"call-1"}

id: 3
event: waiting_approval
data: {"run_id":"run-01","conversation_id":"conv-01","seq":3,"kind":"waiting_approval","tool_name":"refund.issue","approval_id":"ap-01J..."}
```

### Resume after approval: `POST /agent/resume`

```json
{
  "run_id": "run-01",
  "approval_id": "ap-01J..."
}
```

For long histories call `runner.Compact(ctx, convKey, binding, "")` with an `ai.Compactor`. Before reusing provider snapshots, `aiagent.ContextMatches` ensures the snapshot still matches the active binding and revocation state.

## Troubleshooting

| Symptom | Check & Fix |
|---|---|
| `UOW_BUSY` returned | Caller wrapped `runner.Start` or `runner.Resume` inside `uow.Within`; remove the outer transaction |
| `422 VALIDATION_FAILED` | Missing `conversation_id`/`message` on `StreamHandler` or `run_id`/`approval_id` on `ResumeHandler` (rejected before opening SSE) |
| `AIAGENT_DURABLE_STORE_REQUIRED` | `RequireDurable: true` requires `aiagentdb.NewStore(db, d)` instead of an in-memory store |
| Stream cut off mid-response | Ensure reverse proxies disable buffering (`X-Accel-Buffering: no` is sent automatically) and SSE routes bypass generic `SecurityHeaders` |

## Next Steps

- **[AI Workspaces & Policies](workspaces-and-policies.md)**: Restrict which tools each org's assistant can call and enforce platform kill-switches.
- **[Multi-Org Single-Install MCP Server & Client](mcp.md)**: Expose the exact same tool catalog to IDE MCP clients.
