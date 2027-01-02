---
title: Assembling Reliable Event Delivery (Local Events, Outbox, and Inbox)
sidebar_label: Reliable Delivery
description: Complete guide to wiring Local Event Bus, bounded Outbox/Inbox Stores, and PostgreSQL UOW together, with a deep dive into lease tokens, row-locked processing, and manual dead-letter replay.
---

> **Where You Are in the Architecture**: `Inside Application Transaction` **`[ Local Bus + Outbox Publisher ]`** `→ UOW Completion (Same-Tx Persistence) →` **`[ Outbox Worker (Short-Tx Claim + Outside-Tx Broker Send) ]`** `→` **`[ Inbox Receiver (Verify, Persist & Deduplicate) + Inbox Worker (Row-Locked Same-Tx Processing) ]`**
>
> **Prerequisites**: Read [Integration Events](integration-events.mdx) first. This page applies to PostgreSQL/NATS applications with a trusted Scope, deployed `events/postgres.Migrations` (including capacity migrations), and separated `appPool` / `queuePool` pools.

## Why Use Two DB Pools and Attach Bus/Publisher to the UOW Resource?

Developers new to panGOlin event wiring often ask two questions:
1. **Why can't we just create an `outbox.Publisher` and call it directly instead of wrapping it inside `eventpg.Resource` for `uow.NewManager`?**
   Because wiring `Local Bus` and `Outbox Publisher` into the UOW Resource is what enables the framework to run **"Flush → drain Local Events → validate & write Outbox in the same transaction → single Commit"** during one unified completion phase. Calling `publisher.Publish` without this wiring fails closed and never degrades into an unreliable direct Broker send.
2. **Why separate `appPool` and `queuePool`?**
   - **`appPool` (least-privilege business account)**: Protected by full owner RLS; executes standard business transactions and same-transaction Outbox writes.
   - **`queuePool` (queue operations account)**: Handles background Outbox claiming, Inbox ingestion, retries, and capacity management (**never hand it to general business Repositories**). Both point to the same business database; cross-DB atomicity is not promised.

---

## 1. Complete Assembly File: `setup/events.go`

Drop the complete file below directly into your Go module (run `go build ./...` to verify assembly):

```go
package setup

import (
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	eventpg "github.com/pangolin-framework/pangolin/events/postgres"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EventServices wires PostgreSQL UOW, Local Event Bus, and the bounded Outbox/Inbox Store together.
// Callers must deploy events/postgres.Migrations and CapacityMigrations beforehand and register all event schemas in registry.
func EventServices(
	appPool, queuePool *pgxpool.Pool,
	registry *distributed.Registry,
	bus *local.Bus,
	retry outbox.Policy,
	capacity eventpg.Capacity,
) (uow.UnitOfWorkManager, *outbox.Publisher, *eventpg.Store, error) {
	// Step 1: Build a bounded Outbox/Inbox Store protected by capacity limits.
	// When backlog hits the limit, new writes are rejected (429) and the business transaction rolls back, preventing unbounded queue growth from exhausting the DB.
	store, err := eventpg.NewBoundedStore(queuePool, retry, capacity)
	if err != nil {
		return nil, nil, nil, err
	}
	// Step 2: Build the Outbox Publisher bound to the Schema Registry and Store.
	publisher, err := outbox.NewPublisher(registry, store)
	if err != nil {
		return nil, nil, nil, err
	}
	// Step 3: Wrap the base postgres.Resource with eventpg.Resource
	// to formally connect Local Bus and Outbox Publisher into UOW Completion.
	resource := &eventpg.Resource{
		Base:      &postgres.Resource{Pool: appPool},
		Local:     bus,
		Publisher: publisher,
	}
	// Step 4: Build the integrated UOW Manager for Application Services.
	manager, err := uow.NewManager(resource, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return manager, publisher, store, nil
}
```

### Parameter Checklist
- **`capacity` (Bounded Backpressure)**: Both Outbox and Inbox limits must be positive integers, and `eventpg.CapacityMigrations` (subdirectory `capacity_migrations`) must be applied during deployment. When full, writes return `429` and roll back the business transaction.
- **`registry` (Event Contract Registration)**: Explicitly register every `distributed.Schema{Type, Version, Required, Validate}`; never alter a published `(Type, Version)` retroactively.
- **`retry` (Retry Policy)**: `Lease`, `SendTimeout`, `RetryInitial`, `RetryMax`, and `MaxAttempts` must all be positive, **`SendTimeout` must be strictly less than `Lease`** (preventing lease expiration and duplicate claiming before a slow send times out), and `JitterFraction` must be between `0–1`.
- **Publishing from Business Logic (One-Line Helper)**: After writing business data inside a writable UOW callback, publish a JSON event using the context-aware helper bound to a default Producer:

```go
if err := publisher.ForProducer("bookstore").PublishJSON(workCtx, "bookstore.book.created", 1, book); err != nil {
	return err
}
```

`PublishJSON` (and the underlying `distributed.NewEnvelope`) automatically populates the trusted Tenant/Scope from `scope.Current(workCtx)`, uses the active OperationID from `uow.Current(workCtx)` as default `CorrelationID` / `CausationID`, generates an event ID and UTC timestamp, marshals `payload` to JSON, and hands it to `publisher.Publish` for full Registry Schema validation, owner checks, and W3C `traceparent` injection—missing a valid UOW or Scope always fails closed. To override fields manually, pass options such as `distributed.WithCorrelationID(...)`, `WithCausationID(...)`, or `WithEventID(...)`, or construct a `distributed.Envelope` directly and call `publisher.Publish(workCtx, envelope)`.

---

## 2. Local Events: In-Process, Same-Transaction Module Collaboration

Ideal for in-process follow-up actions that **"must succeed or roll back in the same transaction as the main business write"** (such as updating an aggregate summary inside the same monolith when an order is created):

- Register and seal handlers via `local.NewBus(Limits, handlers...)`. Each handler binds to a concrete Go event type; lower `Priority` values run first (ties follow registration order).
- Enqueue inside the business callback via `bus.Enqueue(workCtx, evt)`. **`SaveChanges` does not dispatch Local Events**—they are drained iteratively in FIFO order and flushed only during UOW completion.
- Exceeding `MaxEventsPerUOW` / `MaxDispatchDepth` or returning an error from any handler fails and rolls back the entire transaction.
- **❌ Never perform irreversible external side effects inside a Local Event handler** (such as sending real emails or calling a third-party payment API)—publish an Outbox Integration Event for those instead!

---

## 3. Outbox Worker vs. Inbox Consumer: Why Their Transaction Designs Are Exact Opposites

This is one of the most critical architectural distinctions in distributed systems—keep the two flows crystal clear:

```text
[ Outbox Worker (Sender): Claim in short tx ──▶ Release lock, send to Broker outside tx ──▶ Verify lease_token & mark sent ]
  Why: Never hold a DB transaction and row lock open across network I/O to NATS!

[ Inbox Consumer (Receiver): Receiver verifies & persists before ACK ──▶ Worker holds row lock "inside one business tx" to run logic + mark processed ]
  Why: Business state updates and "marking this event processed" must be atomic—otherwise a crash before marking causes duplicate charges!
```

### Outbox Worker Essentials
- `outbox.NewWorker(store, broker, retry, workerName, authorize)`: Generates a unique **`lease_token`** on every claim and sends to the Broker **outside the transaction**; only after the Broker confirms durable persistence and routing does it mark the row `sent` using that same `lease_token`. If a worker stalls and times out, its stale token cannot overwrite a newer lease claimed by another worker.
- NATS streams must use `FileStorage`, with matching `subject` / `stream` / `durable consumer` configuration. On shutdown, stop claiming first, drain in-flight work, and close DB pools and the NATS connection last.

### Inbox Receiver & Worker Essentials
- **Receiver (Deduplicated Ingestion)**: `inbox.NewReceiver(store, registry, group, verify, alert)` validates the full Envelope and trusted producer and persists it to the Inbox table before calling ACK. `verify` must rely on trusted Broker ACL/session/route information—**never blindly trust `Envelope.Producer`**. Duplicate `(group, event_id)` deliveries are automatically deduplicated; if the same ID arrives with different content, it is quarantined and triggers `alert`.
- **Worker (Same-Transaction Processing)**: `inbox.NewWorker(store, manager, group, bind, handler, maxAttempts, retry)` builds a fresh service context via `bind` and re-verifies the current Scope on every execution (never reusing an ended HTTP context). Authorization denials or confirmed rollbacks apply bounded backoff or quarantine so a single poison message cannot block the entire queue; if `Commit Unknown` occurs, it never falsely declares failure or resets status.
- Events and background jobs can use `distributed.Execution.Run` to uniformly rebind the service identity and Scope and re-verify the action after new root UOW admission (user-delegated jobs also re-verify the user's current eligibility).

---

## 4. At-Least-Once Delivery, Dead-Letter Replay, and Retention Policy

1. **Idempotency Responsibility for External Side Effects**: Outbox/Inbox provides **at-least-once** delivery guarantees and does not claim end-to-end exactly-once semantics. When a consumer invokes external payment or email APIs, generate a stable external idempotency key with `inbox.ExternalKey(group, event, operation)` paired with an idempotent provider, or dispatch via another Outbox event.
2. **Manual Dead-Letter Replay (`ReplayDead`)**: Executed via `eventpg.NewMaintenance(...).ReplayDead` in a dedicated operations UOW (using `queuePool`), requiring a trusted owner, dedicated permission, and same-transaction Audit. Replay preserves the original `EventID`, version, and complete Envelope; `processed` events can never be reset.
3. **Cleanup and Retention Window (`Purge`)**: `Purge` only removes `sent` / `processed` records past the retention period; `pending` / `dead` rows are always kept. Ensure **Inbox retention is longer than "Broker retention + manual replay window"**—otherwise premature cleanup could cause a replayed message to be mistaken for a brand-new event.

:::tip[New in v0.9.0]

Pass `broker.CheckPayload` to `outbox.NewPublisherWithAdmission` to check the entire envelope, message ID and expected stream headers before commit. Offline producers can use `nats.PayloadAdmission(stream, limit)` with the lower of the server and stream limits. Oversized messages block commit. [Discarded Nested branches](../data/nested-uow.md) leave no Outbox entries.

Run the [Domain Event example with SQLite](../domain/domain-event.md) to trace handler order before commit and compare the order and receipt records after success and failure.

:::

> **Docker-free end-to-end sample (`v0.12.0-dev`)**: Run `go run ./outbox-inbox` from `examples/basics` for a real SQLite walkthrough of `events/database.NewBoundedStore`, fenced `outbox.Worker` dispatch, `inbox.Receiver` deduplication and content-conflict alerting, and single-transaction `inbox.Worker` projection (replacing the M1 hand-rolled `examples/bookstore/infrastructure/replication.go`).

## Next Steps

- Haven't covered duplicate Command protection yet? Read **[Command Idempotency and Result Reconciliation](../data/idempotency.md)**.
- Need to push committed backend events to browser clients in real time? Read **[Real-Time Notifications with SignalR](../platform/realtime.md)**.
- Need scheduled or non-event-driven background work? Read **[Persistent Background Jobs](../platform/jobs.md)**.
