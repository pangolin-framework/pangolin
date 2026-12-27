---
title: Workflow Engine (modules/workflow)
sidebar_label: Workflow Engine
description: Contract-first, zero-heavy-dependency DB-backed workflow engine supporting Step, Branch, WaitForEvent, WaitUntil, StepBack, and reverse Compensate.
---

> **Related page**: The Inbox/Outbox event-driven Saga state machine (`modules/processmanager`) now lives on **[Process Manager (Saga)](process-manager-saga.md)**.

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `modules/workflow` (migration `4800005_workflow.sql`) across PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite, while keeping neutral runtime contracts open for external workflow engine sub-modules. `v0.5.1` adds patch migration `4800011_workflow_v051.sql` for full scope owner isolation and hardens `Suspend`/`Resume` gates, transactional state isolation, and event delivery races.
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

## Next Steps

- **[Process Manager (Saga)](process-manager-saga.md)**: Drive cross-module or cross-service Sagas with `modules/processmanager`, Inbox/Outbox, and `TimeoutJobDefinition`.
