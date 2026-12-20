---
title: Domain Events before commit
sidebar_label: Domain Event
description: Follow an order confirmation through the local event queue, handler ordering and rollback when a handler fails.
---

:::tip[New in v0.9.0]

Every confirmed order at the bookstore needs a receipt record. If a required check fails after a receipt has been created, what should remain in the database? Try it with two orders.

:::

## Distinguish requests, facts and external notifications

**A domain event records a fact about a change in the domain model.** The [order aggregate root](aggregate-root.md) returns `OrderConfirmed` when it accepts confirmation. The model is now in the confirmed state. The database transaction can still fail.

| Role | Example | Responsibility |
|---|---|---|
| Command | `ConfirmOrder` | Request confirmation. The order may refuse |
| Domain Event | `OrderConfirmed` | Capture order ID, version and copies at confirmation |
| Local Event | `bus.Enqueue(work, event)` | Dispatch the fact to handlers in the same UOW |
| Integration Event | `order.confirmed` V1 | Publish an explicit versioned contract via the Outbox after commit |

Name events in the past tense and capture only the data handlers need. Leave mutable entities, HTTP requests, contexts and database connections out of the payload. Returning the event from the domain and queuing it in application code keeps the model independently testable.

## Observe commit and rollback with SQLite

Create `playground/event/main.go` at the root of the v0.9.0 development checkout. This standalone example starts immediately after the aggregate returns an event and supplies two sample results. It uses in-memory SQLite, a test tenant and two handlers. No broker is required. The second handler deliberately fails for `O-8`.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	eventdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type OrderConfirmed struct {
	OrderID string
	Version int64
	Copies  int
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func insert(ctx context.Context, statement string, event OrderConfirmed) error {
	binding, ok := scope.Current(ctx)
	if !ok || binding.Ref.Kind != "tenant" {
		return scope.ErrDenied
	}
	executor, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = executor.Exec(ctx, statement, binding.Ref.TenantID,
		event.OrderID, event.Version, event.Copies)
	return err
}

func main() {
	db := must(sqlite.Open(sqlite.Config{Path: "order-events", Memory: true}))
	defer db.Pool().Close()
	const columns = "(tenant TEXT, id TEXT, version INTEGER, copies INTEGER, PRIMARY KEY(tenant,id))"
	must(db.Pool().Exec("CREATE TABLE confirmations " + columns))
	must(db.Pool().Exec("CREATE TABLE receipts " + columns))

	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "clerk", Kind: "user"}, "shop", true
	})
	ctx := must(resolver.Bind(context.Background(), scope.ScopeRef{
		TenantID: "shop", Kind: "tenant", ID: "shop",
	}))

	rejected := errors.New("receipt check failed")
	bus := must(local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4},
		local.Handler{Event: OrderConfirmed{}, Priority: 20,
			Handle: func(_ context.Context, value any) error {
				event := value.(OrderConfirmed)
				fmt.Println("check", event.OrderID)
				if event.OrderID == "O-8" {
					return rejected
				}
				return nil
			}},
		local.Handler{Event: OrderConfirmed{}, Priority: 10,
			Handle: func(work context.Context, value any) error {
				event := value.(OrderConfirmed)
				fmt.Println("receipt", event.OrderID)
				return insert(work, "INSERT INTO receipts VALUES(?,?,?,?)", event)
			}},
	))
	m := must(uow.NewManager(&eventdb.Resource{Base: db, Local: bus}, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: time.Second, MaxRequiresNewDepth: 2,
		DefaultIsolation: uow.Serializable,
	}))

	for _, event := range []OrderConfirmed{
		{OrderID: "O-7", Version: 4, Copies: 99},
		{OrderID: "O-8", Version: 3, Copies: 2},
	} {
		err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if err := insert(work, "INSERT INTO confirmations VALUES(?,?,?,?)", event); err != nil {
				return err
			}
			return bus.Enqueue(work, event)
		})
		if err != nil {
			var tx uow.Error
			if !errors.Is(err, rejected) || !errors.As(err, &tx) || tx.Outcome() != uow.RolledBack {
				panic(err)
			}
		}
		var confirmations, receipts int
		err = db.Pool().QueryRow(
			"SELECT (SELECT count(*) FROM confirmations WHERE tenant=? AND id=?), "+
				"(SELECT count(*) FROM receipts WHERE tenant=? AND id=?)",
			"shop", event.OrderID, "shop", event.OrderID,
		).Scan(&confirmations, &receipts)
		if err != nil {
			panic(err)
		}
		fmt.Println("stored", event.OrderID, confirmations, receipts)
	}
}
```

```sh
go run ./playground/event
```

```text
receipt O-7
check O-7
stored O-7 1 1
receipt O-8
check O-8
stored O-8 0 0
```


## Why does the log say receipt when no row remains?

1. `eventdb.Resource` attaches the same `bus` to the UOW. `Enqueue` captures a snapshot. The root drains the queue in FIFO order before commit. Handlers match the exact concrete type, so `OrderConfirmed` and `*OrderConfirmed` are distinct.
2. For one event, lower `Priority` numbers run first. Ties follow registration order. Although the checker registered first, the receipt writer at 10 runs before the checker at 20. Each handler receives its own copy of the event and a context valid for that call.
3. The receipt for `O-8` was written inside the transaction. The check failed, so both writes rolled back. Terminal output survives rollback. The example uses the pool only for setup and verification after completion. Business writes use `database.Current(work)` to join the same transaction.

## Choose when to deliver

- For local writes that must succeed with the order, use a synchronous handler and propagate errors. New events join the tail of the queue. Exceeding the count or depth limit fails the transaction. Events from a [rolled-back Nested branch](../data/nested-uow.md) are discarded.
- SQL rollback cannot recall an email. For reliable external notification, choose public fields and a schema version, then write to the [Outbox](../events/reliable-delivery.md) inside the transaction. After commit a worker delivers the [integration event](../events/integration-events.mdx). Consumers deduplicate by event ID.
- Use `OnCompleted` for best-effort local statistics after commit. A callback failure cannot change a confirmed commit.

Compare a successful receipt with a failed check in [bookstore checkout](checkout.mdx) to see the order and receipt commit or roll back together.
