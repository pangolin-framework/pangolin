---
title: Workflows & Event-Driven Sagas (Workflow & ProcessManager)
description: Contract-first, zero-heavy-dependency DB-backed workflow engine (WaitForEvent, WaitUntil, Branch, StepBack, Compensate) and event-driven Process Manager (Saga).
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `modules/workflow` (migration `4800005_workflow.sql`) and `modules/processmanager` (migration `4800006_processmanager.sql`) across PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite, while keeping neutral runtime contracts open for external workflow engine sub-modules. `v0.5.1` adds patch migrations `4800011_workflow_v051.sql` and `4800012_processmanager_v051.sql` for full scope owner isolation and hardens `Suspend`/`Resume` gates, transactional state isolation, event delivery races, and `ScheduleTimeout` integration with `jobs/database.Store`.
:::

## DB-Backed Workflow Engine (`modules/workflow`)

`modules/workflow` defines neutral `Runtime`, `Store`, and `Definition` contracts paired with a pure-Go DB-backed `Engine` built on `persistence/uow` and `platform/lock`:

- **Durable Control Primitives**: Supports sequential `Step`, conditional `Branch`, `WaitForEvent`, `WaitUntil`, single-step `StepBack`, and reverse `Compensate`.
- **Concurrency & Tenant Safety**: Protects state advancement with `lock.Locker` and optimistic version checks, automatically deferring wakeups and signals when a tenant is suspended or inactive.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
)

func buildWorkflowEngine(store *wfdb.Store, locker lock.Locker) (*workflow.Engine, error) {
	return workflow.NewEngine(store, workflow.WithLocker(locker))
}

func startApproval(ctx context.Context, eng *workflow.Engine, initialData any) (workflow.Instance, error) {
	return eng.Start(ctx, "expense-approval", initialData)
}
```

## Event-Driven Process Manager / Saga (`modules/processmanager`)

For cross-module or cross-service orchestration, `modules/processmanager` drives durable Sagas from Inbox events and Outbox commands:

- **Atomic Inbox/Outbox Advancement**: `HandleInboxEvent` correlates by `CorrelationID`, advancing state, emitting follow-up Outbox events, and scheduling timeouts inside the same UOW transaction.
- **Effectively-Once Timeout Protection**: Each scheduled timeout carries a unique `timeout_token` dispatched via `TimeoutJobDefinition`; `HandleTimeout` rejects stale tokens if the Saga has already moved on.
- **Automatic Reverse Compensation**: On step failure or timeout, executed steps are compensated in reverse order to preserve eventual consistency across services.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
)

func buildProcessRunner(store *pmdb.Store) (*processmanager.Runner, error) {
	return processmanager.NewRunner(store)
}

func onPaymentTimeout(ctx context.Context, runner *processmanager.Runner, correlationID, jobID string) (bool, error) {
	return runner.HandleTimeout(ctx, "order-saga", correlationID, jobID)
}
```
