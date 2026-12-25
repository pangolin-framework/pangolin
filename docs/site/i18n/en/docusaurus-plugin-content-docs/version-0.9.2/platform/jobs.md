---
title: Persistent Background Jobs (Jobs)
sidebar_label: Jobs & Cron
description: Learn how to enqueue deferred or long-running tasks into the PostgreSQL queue in the same transaction as business data, execute them reliably with standalone service credentials and lease tokens, and safely manage retries, cancellations, and replays.
---

> **Where you are in the architecture**: `Inside API Write Transaction (store.Enqueue commits with business write) →` **`[ PostgreSQL Jobs Queue → Standalone jobs.Worker (short lease claim + re-verify service permissions + bounded retries) ]`**
>
> **Recommended prerequisites**: Complete [Assembling PostgreSQL](../data/postgresql.md) and [Resource Scopes](../security/resource-scopes.md) first.

## Why Not Just Spawn `go sendReceipt()`?

Spawning a goroutine in Go is so effortless that many developers fire off receipt emails, report generation, or external webhooks with `go func() { ... }()`. In production, that causes four fatal flaws:
1. **Vanishes on restart**: During a Pod rolling update or OOM restart, every in-memory goroutine disappears without a trace.
2. **Unbounded backpressure**: A sudden burst of 100,000 requests spawns 100,000 goroutines, overwhelming external services and your own database.
3. **Reusing a cancelled HTTP context**: As soon as the HTTP response returns `200`, `r.Context()` is cancelled, causing background goroutines to fail immediately.
4. **Runs even when business data rolls back**: The database transaction later rolls back, yet the spawned goroutine has already emailed the receipt to the customer!

panGOlin's `platform/jobs` eliminates all four problems with **same-transaction persistent enqueue + lease-based Worker + standalone re-authorization** (using **at-least-once execution**, so external calls must pass `job.ID` as a stable idempotency key).

---

## 1. Deploy the Jobs Schema

During deployment, pass the `migrations` subdirectory of `platform/jobs/postgres.Migrations`—alongside Tenant, Scope Catalog, and Audit migrations—to the single Goose Runner described in [Database Migrations](../data/migrations.md), and declare that `jobs` depends on `scope`. Neither the API nor the Worker database role may be a table owner or superuser.

---

## 2. Complete Wiring Example: `setup/jobs.go`

You can place the following complete file in your own project at `setup/jobs.go` (verifiable with `go build ./...`). The injected `sendReceipt` function must forward `job.ID` as `idempotencyKey` to the idempotent external service:

```go
package setup

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobpg "github.com/pangolin-framework/pangolin/platform/jobs/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Receipt is the versioned payload schema for the background job (business parameters only; never credentials or permissions).
type Receipt struct {
	ReceiptID string `json:"receipt_id"`
}

// ReceiptWorker assembles the persistent Job Store and background Worker.
// Note: This function only performs wiring—it does not connect, run migrations, or start the Worker;
// queuePool is owned by the database module and closed after shutdown drain.
func ReceiptWorker(
	queuePool *pgxpool.Pool,
	config jobs.Policy,
	bind jobs.Bind,
	checkActor jobs.CheckActor,
	authorize func(context.Context, string) error,
	sendReceipt func(context.Context, string, string) error,
) (*jobpg.Store, *jobs.Worker, error) {
	if sendReceipt == nil {
		return nil, nil, jobs.ErrInvalid
	}

	// Step 1: Define a strict payload decoder (rejecting unknown fields and empty values) for both enqueue validation and execution decoding.
	decode := func(raw json.RawMessage) (Receipt, error) {
		var receipt Receipt
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&receipt) != nil || receipt.ReceiptID == "" {
			return receipt, jobs.ErrInvalid
		}
		return receipt, nil
	}

	// Step 2: Create a versioned Job Registry (setting a 64 KiB cap per payload).
	registry, err := jobs.NewRegistry(64*1024, jobs.Definition{
		Type:     "receipt.send",
		Version:  1,
		Validate: func(raw json.RawMessage) error { _, err := decode(raw); return err },
		Handle: func(ctx context.Context, job jobs.Job) error {
			receipt, err := decode(job.Payload)
			if err != nil {
				return err
			}
			// Pass the stable job.ID as an external idempotency key to prevent duplicate emails under at-least-once execution.
			return sendReceipt(ctx, receipt.ReceiptID, job.ID)
		},
	})
	if err != nil {
		return nil, nil, err
	}

	// Step 3: Build the PostgreSQL Job Store and Worker.
	store, err := jobpg.NewStore(queuePool, registry, config, authorize)
	if err != nil {
		return nil, nil, err
	}
	worker, err := jobs.NewWorker(store, registry, config, "receipts", bind, checkActor, nil)
	if err != nil {
		return nil, nil, err
	}
	return store, worker, nil
}
```

### Two Essential Security Callbacks: `bind` and `authorize`

- **`bind` (execution-time re-authorization)**: Each time the Worker claims a Job, it must construct a fresh context from **trusted service credentials**, re-run `Bind(job.Owner)` against current Tenant/Organization eligibility, and verify the `jobs.execute` permission. For organization-level Jobs, a currently valid organization service grant is required (never fall back to the tenant scope).
- **`authorize` and `checkActor`**: `authorize` verifies `jobs.enqueue`, `jobs.cancel`, and `jobs.replay`. If a Job acts on behalf of a user (`Delegated: true`), `checkActor` additionally checks whether that user is still eligible (preventing scheduled jobs of departed users from continuing to run).

---

## 3. Configure Bounded Limits (`jobs.Policy` Recommended Defaults)

panGOlin rejects unbounded queues; every parameter must be an explicit positive value (`JitterFraction` is `0–1`). Start from these baseline values and tune according to measured load:

| Parameter Group | Recommended Baseline | Design Rationale & Constraints |
|---|---|---|
| `Lease` / `ExecutionTimeout` / `CleanupTimeout` | `30s` / `20s` / `5s` | **`Lease` must be strictly greater than `ExecutionTimeout + CleanupTimeout`**, otherwise the lease expires and another worker takes over before the Handler finishes cleanup! |
| `PollInterval` | `100ms` | Polling interval when no work is available |
| `Concurrency` / `BatchSize` | `4` / `32` | Strictly bounds concurrency and never loads the entire table into memory at once |
| `MaxAttempts` / `RetryInitial`–`RetryMax` / `JitterFraction` | `8` / `250ms`–`30s` / `0.2` | Exponential backoff with random jitter to prevent retry storms |
| `MaxPending` / `Retention` | `100000` / `720h` | `MaxPending` includes all retained records; exceeding capacity returns `JOB_CAPACITY_EXCEEDED` (HTTP 429) immediately to protect the database |

---

## 4. Enqueue in Business Transactions, Start, and Clean Up Safely

### Enqueue (Same Transaction as Business Data)
Call `store.Enqueue(work, job)` inside an authorized writable UOW callback:
- `job.Owner` and `job.Actor` must match `Ref` and `Principal` from `scope.Current(work)`; `DueAt` sets the earliest execution time, and `Deadline` must be later than `DueAt`.
- Business writes and Job insertion **Commit/Roll back in the same transaction**; if the transaction fails, no phantom Job is ever left behind.
- Want to connect the API request and background execution in one distributed trace? Populate `job.OperationID` and `job.TraceParent` with `observability.OperationID(work)` and `observability.TraceParent(work)` when enqueuing (used strictly for trace correlation, never for authorization).

### Startup and Graceful Shutdown
- Call `worker.Start()` in your Worker process's `Module.Start`, and register `worker` as a shutdown Participant on the Runtime.
- If a Handler needs to read or write the database, explicitly open a fresh `application.Command` / `Query` inside the Handler (Job state and business transactions remain separate, without claiming cross-process atomic commit).
- Shutdown sequence: withdraw Ready -> stop claiming -> Drain active Handlers -> cancel on timeout and wait for bounded cleanup -> return unfinished leases with valid lease tokens -> close the DB last.

### Cancellation, Dead-Letter Replay, and Purge
- Call `store.Cancel(ctx, id, trace)` or `store.Replay(ctx, id, trace)` inside an authorized writable UOW for the current owner; required Audit records and state updates commit in the same transaction.
- `Replay` **only accepts `dead` jobs still within their `Deadline`** (preserving original ID/owner/schema). If the Deadline has passed, reconcile state first and create a new operation instead of silently extending an expired deadline.
- `Purge` cleans up only succeeded or cancelled terminal records past `Retention`; `dead` records are always preserved for manual inspection and audit.

## 5-Field Cron, Timezones/DST & Per-Tenant Fan-Out

:::tip[New in v0.4.0]
`v0.4.0` extends `platform/jobs` with a pure-stdlib 5-field Cron parser (no `robfig/cron`), leader-elected `CronScheduler`, and cross-3-DB `CronStore` (migration `4700005_jobs_cron.sql`).
:::

- **IANA Timezone & DST Safety**: `jobs.ParseCron` and `CronSchedule.Next(after, loc)` accurately handle spring-forward gaps and fall-back overlaps, plus standard `@hourly`/`@daily`/`@weekly`/`@monthly`/`@yearly` macros.
- **Misfire & Multi-Instance Deduplication**: supports `MisfireSkip`, `MisfireFireOnce`, and bounded `MisfireFireAll` with `platform/lock.Locker` leader election and idempotent `dispatch_key` guards.
- **Per-Tenant Isolated Fan-Out**: when `PerTenant: true`, expands jobs per tenant timezone and exact `ScopeRef` with strict per-tenant failure isolation.

## Next Steps

- Continue to **[Observability and Health Checks](observability.mdx)** to trace end-to-end flows between background jobs and APIs and monitor queue backlog alerts.
- How do you respond to a full-capacity 429 or Broker outage? See **[Capacity, Shutdown, and Recovery](operations.md)**.
