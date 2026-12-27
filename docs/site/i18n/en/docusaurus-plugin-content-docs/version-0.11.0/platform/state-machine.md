---
title: Declarative State Machine
sidebar_label: State Machine
description: Zero-dependency generic state machine with startup graph validation, Mermaid export, strict UOW and tenant boundaries, sync/async guards, permissions, events, and 3-DB transition history.
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `platform/statemachine` and the 3-database history store `platform/statemachine/database` (migration `4800001_statemachine_history.sql`), supporting PostgreSQL (with `FORCE RLS`), MySQL 8.4, and SQLite. `v0.5.1` hardens tenant ownership checks in `CanFire`/`PermittedTriggers`, propagates non-denial authorizer failures fail-closed, and marks the active UOW rollback-only if a mid-transition hook fails.
:::

## Core Design & UOW Transaction Boundary

`platform/statemachine` provides a pure-stdlib, type-safe generic state machine `Definition[E, S, T]` integrated with panGOlin's Unit of Work and multi-tenant boundaries:

- **Startup Graph Validation**: `Build()` rejects empty initial states, undeclared target states, and reports unreachable states via `UnreachableStates()`, with `Mermaid()` emitting `stateDiagram-v2` diagrams.
- **Strict UOW & Tenant Boundary**: `Runner.Fire` requires an active writable `uow.Within` transaction, and `Fire`, `CanFire`, and `PermittedTriggers` all verify entity tenant ownership, preventing out-of-transaction mutations or cross-tenant triggers.
- **Sync/Async Guards & Permissions**: Supports `Permit`, `PermitDynamic`, `InternalTransition`, `Ignore`, `OnEntry`/`OnExit`, `GuardFunc`, and `RequirePermission`; rejected transitions return structured failure reasons.
- **Permitted Action Introspection**: `CanFire` and `PermittedTriggers` let APIs and UIs query available actions for an entity given its current state, permissions, and guards.
- **Same-Transaction Events & History**: Successful transitions publish `StateChangedEvent` inside the UOW, and `platform/statemachine/database.HistoryRecorder` (`WithOnTransition` hook or `LocalHandler`) persists transition history atomically alongside business writes.

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/statemachine"
	smdb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
)

type Order struct {
	ID       string
	TenantID string
	Status   string
}

func buildOrderMachine(store *smdb.HistoryStore) (*statemachine.Runner[*Order, string, string], error) {
	b := statemachine.NewBuilder[*Order, string, string](
		"order",
		func(o *Order) string { return o.Status },
		func(o *Order, next string) { o.Status = next },
	).
		Initial("draft").
		WithEntityID(func(o *Order) string { return o.ID }).
		WithTenantID(func(o *Order) string { return o.TenantID })

	b.State("draft").
		Permit("submit", "pending", statemachine.RequirePermission[*Order, string, string]("orders.submit"))
	b.State("pending").
		Permit("approve", "approved", statemachine.RequirePermission[*Order, string, string]("orders.approve")).
		Permit("reject", "rejected", statemachine.RequirePermission[*Order, string, string]("orders.approve"))
	b.State("approved")
	b.State("rejected")

	def, err := b.Build()
	if err != nil {
		return nil, err
	}
	recorder := smdb.NewHistoryRecorder[*Order, string, string](store)
	return statemachine.NewRunner(def, statemachine.WithOnTransition(recorder.OnTransition))
}

func submitOrder(ctx context.Context, runner *statemachine.Runner[*Order, string, string], order *Order) error {
	_, err := runner.Fire(ctx, order, "submit")
	return err
}
```
