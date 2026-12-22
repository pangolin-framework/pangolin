---
title: Event-Driven Process Manager / Saga (modules/processmanager)
sidebar_label: Process Manager (Saga)
description: Durable Inbox/Outbox-driven Saga state machine with TimeoutJobDefinition, timeout_token effectively-once timeout protection, and automatic reverse compensation.
---

> **Related page**: For the DB-backed single-flow workflow engine (`modules/workflow`), see **[Workflow Engine](workflow-and-saga.md)**.

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `modules/processmanager` (migration `4800006_processmanager.sql`) across PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite. `v0.5.1` adds patch migration `4800012_processmanager_v051.sql` for full scope owner isolation and hardens `ScheduleTimeout` integration with `jobs/database.Store`.
:::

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

## Next Steps

- **[Workflow Engine](workflow-and-saga.md)**: Explore the DB-backed `modules/workflow` engine built on `persistence/uow` and `platform/lock`.
- **[Reliable Delivery (Outbox/Inbox)](../events/reliable-delivery.md)**: Review the transactional messaging guarantees behind `processmanager`.
- **[Persistent Background Jobs](../platform/jobs.md)**: See how `jobs/database.Store` executes `TimeoutJobDefinition`.
