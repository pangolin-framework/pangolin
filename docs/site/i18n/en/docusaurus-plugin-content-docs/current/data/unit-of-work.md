---
title: Using Transactions and Unit of Work (UOW)
sidebar_label: Unit of Work
description: Understand how panGOlin manages database transaction boundaries, nested service calls, and commit outcomes through Unit of Work, avoiding the maintenance risks of manually passing *sql.Tx.
---

> **Where You Are in the Architecture**: `HTTP / Worker Entry → Identity & Tenant Scope →` **`[ Application Service: Open UOW Transaction Boundary ]`** `→ Repository Executes SQL → Outbox Events → Commit → Return Success`
>
> **Recommended Prerequisite**: Read [Structuring Your Application](../concepts/architecture.md) to understand layer responsibilities; if you want to see live database behavior first, complete the [Bookstore Tutorial](../tutorials/bookstore.md).

## Why Unit of Work (UOW)?

In a typical Go project, when there are only one or two tables at the start, many teams write `tx, err := db.BeginTx(...)` directly in the Service and pass `*sql.Tx` or `pgx.Tx` down to every Repository. Once the project grows, that approach quickly runs into 4 classic pain points:

1. **Layer Pollution**: The Application layer is forced to depend on concrete database drivers (`pgx.Tx` or `*sql.Tx`), making unit tests hard to swap and requiring widespread signature changes if you switch databases later.
2. **Hard-to-Share Transactions Across Services**: When `OrderService` calls `InventoryService`, should both open transactions or share the same one? If `InventoryService` calls `Begin` and `Commit` on its own, and `OrderService` fails later, inventory has already been deducted, leaving data half-updated.
3. **Easy to Forget Tenant Isolation or Misuse Auto-commit**: Forgetting to open a transaction, accidentally writing through the pool directly, or forgetting to set PostgreSQL RLS variables inside the transaction can cause data inconsistency or cross-tenant leaks.
4. **Decoupled Business Writes, Event Publishing, and Failure Cleanup**: Disconnecting right after database `Commit`, publishing events before the DB rolls back, or having an inner error swallowed by an outer `if err != nil` and still committing successfully.

panGOlin's **Unit of Work (UOW)** solves these problems with a controlled callback function `Within`:

- **The Application layer only declares "this is a write or read-only operation"**, without touching concrete connections or `Tx` types.
- **Transactions and resources are exclusively managed by the Manager**: It opens the transaction and configures tenant RLS before entering the callback, handles local events, Outbox, and `Commit` together after the callback succeeds, and automatically runs `Rollback` and releases resources within a bounded timeout on any failure (including panics).
- **Transactions propagate down via an immutable `context.Context` nested chain in [`kernel/ambient`](../fundamentals/ambient-scope.md)**: Repositories simply retrieve the current executor from the passed-in `work` context without adding a `tx` parameter to every method signature, while preserving Copy-on-Write isolation across goroutines.

---

## Core Mental Model: Complete Lifecycle of a Write UOW

When your Application service calls `application.CommandResult` (which calls `manager.Within` under the hood), the framework executes strictly in the following order:

```text
Caller passes ctx with Tenant/Scope bound
  │
  ▼
[1. Admission Check]
  ├─ Verify ctx has a valid Tenant / Scope Binding
  ├─ Re-verify current eligibility revision with authoritative source (prevents revoked actors from writing)
  └─ Validate options and compute effective Deadline
  │
  ▼
[2. Acquire Resources & Open Transaction]
  ├─ Acquire connection from pool and Begin transaction (read-only TX also opened when RLS is enabled)
  └─ Write transaction-local Tenant / Owner Scope RLS settings
  │
  ▼
[3. Execute Your Business Callback callback(work)]
  ├─ Call Repositories (sharing the same transaction via database.Current(work))
  ├─ Call other services (with Required, automatically joins the same root transaction)
  └─ Enqueue Local Events or write Outbox (persisted in the same transaction)
  │
  ├── Callback returns error / panic / any child scope fails? ──▶ [Auto Rollback + Release Resources] ──▶ Trigger OnFailed / OnDisposed
  │
  ▼ Callback returns nil (means "request completion", NOT committed yet!)
[4. Completion Phase]
  ├─ Flush pending writes → iteratively drain Local Events in FIFO order
  ├─ Verify no unclosed Rows / Batch, no cancellation, no rollback-only flag
  └─ Execute a single Commit
       ├─ Commit confirmed succeeded ──▶ Record Outcome=Committed ──▶ Release connection ──▶ Trigger OnCompleted / OnDisposed ──▶ Return nil
       ├─ Commit explicitly failed ──▶ Record Outcome=RolledBack ──▶ Release connection ──▶ Trigger OnFailed / OnDisposed ──▶ Return error
       └─ Commit disconnected / timed out (uncertain) ──▶ Record Outcome=Unknown ──▶ Release connection ──▶ Return UOW_COMMIT_UNKNOWN
```

> **Key Concept**: Returning `nil` from your callback only means "the business logic wants to commit"—**it does not mean the data has been persisted to disk**. Only when `CommandResult` / `Within` itself returns `nil` is the database `Commit` confirmed to have succeeded.

---

## Everyday Usage: Recommended High-Level Façades & Full Example

When writing everyday Application Services, panGOlin provides two sets of entry points:

| Entry API | Use Case | Why Recommended? |
|---|---|---|
| `application.Command` / `CommandResult[T]` | **90% of everyday write Use Cases** (create, update, delete) | Automatically applies the unified `ReadWrite + Transactional` policy, adds a `use_case` tracing span, and `CommandResult` only returns result `T` **after `Commit` is confirmed** (returns zero value on failure to prevent leaking uncommitted data). |
| `application.Query` / `QueryResult[T]` | **90% of everyday query Use Cases** | Explicitly applies `ReadOnly` policy (automatically opens a read-only transaction with RLS Adapters), integrates tracing, and directly returns query result `T`. |
| `application.AuthorizedCommandResult[T]` / `AuthorizedQueryResult[T]` | **Sensitive Use Cases needing built-in authorization guards** | Checks entry permissions before the transaction and verifies `ResourcePolicy` inside the transaction, ensuring protection even when called from non-HTTP entry points. |
| `application.Runner` (`RunCommand[T]` / `RunQuery[T]`) | **Single DI injection point combining UOW + authorization + optional idempotency** | Injects `Manager`, `Authorizer`, and neutral `IdempotencyExecutor` once; declares permissions, UOW options, and idempotency key via `CommandSpec` / `QuerySpec`, failing closed if required dependencies are missing. |
| `uow.UnitOfWorkManager.Within` | **Advanced control scenarios** | Used when you need to explicitly override `Propagation: uow.RequiresNew`, specify `Isolation` (such as `uow.Serializable`), or shorten the `Timeout` for a single operation. |

### Full Example: `books/service.go`

Below is a complete `books/service.go` you can drop directly into your project (it compiles directly alongside `books/repository.go` in the next chapter, [Neutral Data Access](database.md)). Pay close attention to the comments in each section:

```go
package books

import (
	"context"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// BookStore is the output interface (Port) defined by the Application layer itself.
// Note: No pgx, database/sql, or any concrete database types appear here,
// keeping the business service pure and making it easy to inject Fake/Stub implementations in unit tests.
type BookStore interface {
	Insert(ctx context.Context, title string) error
	GetTitle(ctx context.Context, id string) (string, error)
}

// Service represents the Application Service for the "books" feature (orchestrating Use Cases and transaction boundaries).
type Service struct {
	transactions uow.UnitOfWorkManager // Depends only on the framework's UOW interface, never takes a connection pool directly
	books        BookStore             // Depends on a small self-defined interface, injected by the composition root
}

// NewService explicitly injects all dependencies via constructor (panGOlin does not use global variables or implicit containers).
func NewService(transactions uow.UnitOfWorkManager, books BookStore) *Service {
	return &Service{transactions: transactions, books: books}
}

// Create is a typical write Use Case (Command).
// Step 1: Perform pure in-memory input validation outside the transaction to avoid wasting DB connections on invalid requests.
// Step 2: Call application.Command to open a writable transaction; all data mutations happen within the work context.
func (s *Service) Create(ctx context.Context, title string) error {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		return fmt.Errorf("book title is required")
	}

	// application.Command opens a UOW with ReadWrite + Transactional and attaches Tracing automatically.
	// Important: All data access inside the callback MUST use the passed-in work context, never the outer ctx!
	return application.Command(ctx, s.transactions, func(work context.Context) error {
		// Any subsequent writes to a second table or Outbox events added here will share the same transaction automatically:
		// if any step returns an error, the framework rolls back the entire transaction.
		return s.books.Insert(work, cleanTitle)
	})
}

// GetTitle is a typical query Use Case (Query).
// Uses the generic function application.QueryResult[string] to return the query result directly,
// without declaring var title string outside and assigning through a closure.
func (s *Service) GetTitle(ctx context.Context, id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", fmt.Errorf("book id is required")
	}

	// QueryResult opens a UOW with ReadOnly:
	// - With the PostgreSQL RLS Adapter, the framework automatically opens a read-only transaction and applies tenant RLS.
	// - If code inside the callback accidentally attempts a write, UOW rejects it immediately with ErrReadOnly.
	return application.QueryResult(ctx, s.transactions, func(work context.Context) (string, error) {
		return s.books.GetTitle(work, id)
	})
}

// CreateIsolatedAudit demonstrates when to use manager.Within directly:
// Only when a sub-operation must commit independently of the outer transaction (e.g., an audit/log record
// that must persist regardless of whether the outer business operation rolls back) should you specify Propagation: uow.RequiresNew.
func (s *Service) CreateIsolatedAudit(ctx context.Context, title string) error {
	return s.transactions.Within(ctx, uow.Options{
		Mode:        uow.ReadWrite,
		Propagation: uow.RequiresNew, // Opens an independent root UOW, new connection, and transaction that commits independently (does not mutate parent view)
	}, func(work context.Context) error {
		return s.books.Insert(work, "[audit] "+strings.TrimSpace(title))
	})
}
```

### Section-by-Section Walkthrough: Why Write It This Way?

1. **Why declare the `BookStore` interface in package `books` instead of using a generic framework CRUD?**
   panGOlin advocates defining small, precise interfaces (Ports) driven by business needs, such as `Insert` and `GetTitle`. This completely decouples the Application layer from PostgreSQL / MySQL / SQLite. To see how the composition root implements this interface, read the next chapter: [Neutral Data Access & Database Selection](database.md).
2. **Why put input validation before `application.Command`?**
   Opening a UOW borrows a connection from the pool and starts a transaction (plus performs an authoritative eligibility check). Keeping format validation that doesn't touch the DB outside the UOW shortens lock and connection hold times and prevents invalid requests from dragging down throughput.
3. **Why must you pass `work` inside the callback instead of the outer `ctx`?**
   The outer `ctx` only carries identity and tenant Scope—**it does not have a UOW transaction view attached yet**. When a Repository calls `database.Current(work)`, it retrieves the controlled transaction executor from `work`; if you accidentally pass the outer `ctx`, the Repository will reject the call with an error because no valid UOW is found (it will never silently fall back to pool auto-commit).
4. **Why wrap queries in `QueryResult` too? Can't we just `SELECT` directly from the Pool?**
   No. In a multi-tenant and RLS architecture, even reads must set transaction-local tenant/owner variables inside a transaction so the database layer enforces cross-tenant read isolation. Therefore, panGOlin enforces that without an active UOW Scope, business Repositories reject even read operations.
5. **How does this code connect to a real database?**
   The composition root creates a `database.Resource` and `uow.NewManager` and passes them to `NewService`; before calling `Create` / `GetTitle`, the HTTP or Worker entry establishes a [verified tenant context](../security/multi-tenancy.md). You can compare this with `examples/bookstore/application/books.go` in the repo, which uses `application.CommandResult` to wrap writing a book and writing an Outbox event in the same transaction.

---

## Choose a propagation mode

In real-world projects, Service A often calls Service B, and both wrap their methods in UOW. You need to decide their transactional relationship:

### 1. `uow.Required` (Default): Live Together, Die Together — Share the Same Root Transaction

```text
Service A: Command (ReadWrite) ─────────[ Root TX #1 Starts ]─────────┐
   │                                                                  │
   ├─ Insert Order (SQL 1)                                            │
   ├─ Call Service B: Command (Required) ──▶ Joins Root TX #1         │
   │     ├─ Reserve Inventory (SQL 2)                                 │
   │     └─ If error returned here ──▶ Root TX #1 marked rollback-only!│
   │        (Even if Service A swallows error, whole TX rolls back)   │
   └─ Service A callback ends ──────────────────────────────▶ Single Commit / Rollback
```

- **Child scopes do not commit on exit**: Only when the outermost root scope finishes is the single `Commit` executed.
- An ordinary `Required` failure marks the nearest `Nested` scope, or the root if there is none. An options conflict blocks the entire transaction. Catching an error cannot clear a mark.
- **Read-only child views restrict permissions**: Calling `Query` (read-only `Required`) inside a writable root transaction is allowed, but **writes are forbidden** inside that read-only child view, and the child `work` context becomes invalid immediately after the child callback returns (the parent `work` remains usable).
- **Cannot upgrade to writable**: When the outer scope is `ReadOnly`, an inner call requesting `ReadWrite` + `Required` fails immediately due to option conflict (`ErrOptionsConflict`).

### 2. `uow.RequiresNew`: Open an Independent Transaction and Connection (Supports Concurrent Goroutines)

```text
Service A: Command (ReadWrite) ──[ Root TX #1 (Conn #1) ]───────────────────────▶ If parent fails: Rollback #1
                                          │
                                          ├── goroutine 1: RequiresNew ──[ Independent TX #2 (Conn #2) ]──▶ Independent Commit #2
                                          └── goroutine 2: RequiresNew ──[ Independent TX #3 (Conn #3) ]──▶ Independent Commit #3
```

- Ideal for **"even if the main flow fails later, this record must be kept"** (e.g., independent security events, failed deduction logs, external webhook receipt logs) and **"safely running independent database work concurrently across multiple goroutines within an already-authorized parent operation"**.
- **Immutable Ambient UOW model**: `RequiresNew` creates a brand-new independent root UOW and independent connection via [`kernel/ambient`](../fundamentals/ambient-scope.md)'s Copy-on-Write chain, **without mutating or suspending parent node state**. Thus multiple goroutines can **concurrently call `Within(..., RequiresNew)`** on the same valid parent `work` context, sharing the same stateless Repository instance while each holds its own transaction and connection, free of deadlocks and cross-contamination.
- **Three important constraints to remember**:
  1. **It is NOT a Savepoint**: Data committed by a child transaction is NOT undone if the parent transaction rolls back later; likewise, the child transaction **cannot see** uncommitted data from the parent transaction.
  2. **Requires extra connections and beware of lock contention**: Every concurrent `RequiresNew` borrows an independent connection from the pool. Ensure pool capacity supports your concurrency; if the child tries to update a row already locked by the parent transaction (or SQLite's single-writer lock), it will fail according to `Timeout` rather than falling back to sharing the parent transaction.
  3. **Cannot smuggle privileges or extend deadlines**: `RequiresNew` inherits the parent's Tenant, Principal, Scope Binding, and remaining Deadline, and its nesting depth is capped by `MaxRequiresNewDepth`. If the parent UOW has already entered completion or is closed, it fails closed (`ErrBusy` / `ErrClosed`). If you spawn concurrent `RequiresNew` goroutines inside a parent UOW, you must wait for them with `sync.WaitGroup` before the parent callback returns.

### 3. `uow.Detach(ctx)`: Detach from the Current UOW to Start an Independent Top-Level Operation

If you need to launch a **completely independent top-level UOW** in a concurrent goroutine (not subject to the parent UOW's lifecycle or `MaxRequiresNewDepth`, and re-running `scope.Admit` against the latest authoritative revision before entering), call `uow.Detach(ctx)`:

```go
// Detach clears the current UOW view, completion markers, and all attached resource slots via ambient.Var.Clear
// (including database/postgres Executor and Local/Outbox queues), ensuring the parent connection is never leaked;
// while preserving verified Identity, Tenant, ScopeBinding, Telemetry, and Deadline.
detached := uow.Detach(work)

// detached can be safely handed to concurrent goroutines to start independent top-level UOWs (each re-runs scope.Admit).
err := application.Query(detached, s.transactions, func(topWork context.Context) error {
	return s.books.CheckSomething(topWork)
})
```

> **Hands-on Verification**: To see "parent rolls back, child commits, stale Scope fails" on a real PostgreSQL instance, run the [Transaction Propagation Tutorial](../tutorials/transactions.mdx).

---

## Common Pitfalls & Anti-Patterns (Must-Read for Newcomers)

Here are the 5 most common traps when moving from traditional Go projects to panGOlin:

### Pitfall 1: Running Parallel SQL on the Same UOW, or Letting a Background Goroutine Keep Using an Expired `work`

```go title="Anti-pattern: Never share a single connection for parallel DB queries without opening a new UOW ❌"
application.Command(ctx, s.transactions, func(work context.Context) error {
	// ❌ Mistake 1: A single UOW binds a single database connection (one underlying connection can only execute one SQL at a time);
	//    spawning a goroutine to call Repository on the same work triggers ErrBusy and rolls back the transaction!
	// ❌ Mistake 2: Returning from the callback without waiting for the goroutine closes the connection, giving the background goroutine ErrClosed!
	go func() {
		_ = s.books.Insert(work, "async-book")
	}()
	return s.books.Insert(work, "sync-book")
})
```

**✅ Correct Approach (choose one based on your need)**:
1. **Need concurrent DB operations (parallel queries / independent writes within the same request)**: Share the same stateless Repository, and inside each goroutine open an independent UOW and DB connection via **`Propagation: uow.RequiresNew`** (waiting with `wg.Wait()` before the parent callback exits) or **`uow.Detach(work)` + a new top-level `Within`**.
2. **Need reliable background work outliving the request lifecycle**: Write to [Outbox](../events/reliable-delivery.md) or [Persistent Background Jobs](../platform/jobs.md) within the same transaction, and let an independent Worker open a new UOW to execute it.

### Pitfall 2: Swallowing an Inner Error and Assuming the Outer Transaction Will Still Commit

```go title="Anti-pattern: Swallowing an error from a Required child transaction ❌"
application.Command(ctx, s.transactions, func(work context.Context) error {
	if err := s.inventory.Reserve(work, itemID); err != nil {
		// ❌ Even if you don't return err here, the failed Required child TX inside Reserve already marked the root rollback-only!
		// When this callback returns nil, Commit will still fail with ErrRollbackOnly.
		log.Printf("reserve failed, ignore: %v", err)
	}
	return s.orders.Save(work, order)
})
```

Use a [Nested savepoint](nested-uow.md) for an optional step that must commit with the order. Use `RequiresNew` for an independent commit.

### Pitfall 3: Touching the Database or Performing Unlosable Side Effects Inside `OnCompleted`

```go title="Anti-pattern: Writing to DB or sending critical notifications inside completion hooks ❌"
scope, _ := s.transactions.Current(work)
_ = scope.OnCompleted(func(hookCtx context.Context, c uow.Completion) error {
	// ❌ When OnCompleted runs, the original TX and connection are already released—hookCtx has no old UOW Executor!
	// ❌ Furthermore, if sending the email fails or the process crashes here, the TX already committed and the email is lost forever.
	return s.mailer.SendReceipt(hookCtx, orderID)
})
```

**✅ Correct Approach**: `OnCompleted` / `OnFailed` / `OnDisposed` are only suited for "best-effort local observability" (such as incrementing metrics or issuing local cache invalidation hints). Any follow-up work that **must execute reliably** (sending emails, syncing other modules, calling payment gateways) must be written to [Outbox](../events/reliable-delivery.md) inside the transaction.

### Pitfall 4: Ignoring `UOW_COMMIT_UNKNOWN` and Unconditionally Retrying Writes on Any Error

When a network blip occurs or the database restarts right as `Commit` responds, the transaction **might have already persisted, or might not have**. In this situation panGOlin does not pretend it didn't happen—it explicitly returns `uow.ErrCommitUnknown` (`Outcome() == uow.Unknown`).

```go title="Best practice: Recognize UOW_COMMIT_UNKNOWN and reconcile ✅"
err := s.books.Create(ctx, title)
if err != nil {
	if errors.Is(err, uow.ErrCommitUnknown) {
		// ✅ Never auto-retry Create!
		// Extract OperationID from uow.Error to query via idempotency key or let the client reconcile with the original Idempotency Key.
		var uowErr uow.Error
		if errors.As(err, &uowErr) {
			log.Printf("commit outcome unknown: op=%s scope=%s", uowErr.OperationID(), uowErr.ScopeID())
		}
		return err
	}
	return err
}
```

> For complete duplicate-submission protection and reconciliation patterns, see [Command Idempotency & Reconciliation](idempotency.md).

### Pitfall 5: Mistaking `SaveChanges` for `Commit`

`scope.SaveChanges(work)` only flushes buffered changes to the current transaction (with `pgx`, SQL is usually sent directly to the transaction anyway). **It does NOT commit the transaction, does NOT drain Local Events, and does NOT trigger completion hooks**; if the callback fails afterward, previously flushed data will still roll back as a whole.

---

## Advanced Options, Deadlines, and Support Boundaries

### 1. Quick Reference for `uow.Options`

| Option | Allowed Values & Default | Practical Notes & Constraints |
|---|---|---|
| `Mode` | Default `AccessDefault` (equivalent to `ReadOnly`), `ReadOnly`, `ReadWrite` | Defaults to read-only when unspecified to prevent accidental writes. |
| `Transaction` | Default `TransactionAuto`, `Transactional`, `NonTransactional` | `ReadWrite` forces a transaction; Adapters with transaction-local RLS open a transaction even for `ReadOnly`. `NonTransactional` applies only to read-only resources that don't rely on RLS; **non-transactional writes are not supported**. |
| `Propagation` | `Required` / `Nested` / `RequiresNew` | Defaults to `Required`. All three preserve Tenant, Principal and ScopeRef. |
| `Isolation` | Default `IsolationDefault`, `ReadCommitted`, `RepeatableRead`, `Serializable` | If a `Required` child scope specifies a level, it must match the parent transaction; with SQLite, the Manager must explicitly set `DefaultIsolation: uow.Serializable`. |
| `Timeout` | Zero value (inherits default or parent remaining deadline) or positive value | Setting a positive value on a child scope **can only shorten** the deadline, never extend the parent's deadline. Connection acquisition, Begin, SQL, completion, and Commit are all governed by the effective Deadline. |

### 2. Manager Startup Configuration (`uow.DefaultOptions`)

When the composition root calls `uow.NewManager(resource, opts)`, all four of the following fields must be positive (otherwise startup fails immediately):

- `DefaultTimeout`: Default overall deadline for top-level operations.
- `CleanupTimeout`: Independent bounded timeout for executing Rollback and resource cleanup after failure or timeout (prevents an already-canceled main context from blocking Rollback).
- `HookTimeout`: Independent per-observer timeout for `OnCompleted` / `OnFailed` / `OnDisposed`; observer errors or panics are only logged and never turn an already-confirmed Commit into a failure.
- `MaxRequiresNewDepth`: Maximum nesting depth allowed for `RequiresNew`, preventing infinite recursion from exhausting the connection pool.
- `MaxNestedDepth` defaults to 8 and `MaxNestedCount` to 128 per root.

### 3. Retry Policy and Streaming Boundaries

- **Manager never automatically re-runs callbacks**: Only when the upper layer explicitly determines "confirmed rolled back (not `Unknown`)", "Use Case is retryable", and bounded backoff is configured may the outer layer start a new root UOW to retry the entire Use Case.
- **HTTP and Streaming**: HTTP write endpoints can use the shared `transport/http.Command` to guarantee "2xx is returned only after Commit succeeds" (it refuses to join an existing outer UOW); long-lived connections like SSE/WebSocket should call `StreamOperation` per interaction to open a short UOW—**never wrap the entire streaming connection in a single long transaction**.
- **Explicitly not provided**: Non-transactional business writes, Suppress (suspending a transaction for non-transactional work), distributed atomic commits across multiple databases, and implicit auto-retries. See [Feature Compatibility](../reference/compatibility.md) for full boundaries.

---

## Use Ent inside a transaction

:::tip[New in v0.9.0]
Create the driver with `persistence/ent.NewDriver(resource.Dialect())`. Pass the Within context to all queries and writes. Calls outside a UOW return `UOW_REQUIRED`. `client.Tx` joins the transaction and an inner rollback prevents root commit. On SQLite a writable `RequiresNew` returns `UOW_SQLITE_WRITER_CONFLICT` once an ancestor has written through the same pool. Use `Required` for a shared rollback. See **[Ent Adapter](ent-adapter.md)** for full setup and usage.
:::

## Keep checkout open after an optional step fails

:::tip[New in v0.9.0]

Inside a writable Command, apply a coupon in a Nested scope. Continue only after confirmed rollback for the application error ErrCouponExpired. This example uses context, errors and persistence/uow.

:::

See the [checkout example and recovery rules](nested-uow.md) and [price snapshots](value-objects.md).

## Adoption Checklist & Next Steps

Before adopting UOW in your first business module, quickly verify:

- [ ] Application Services depend only on `uow.UnitOfWorkManager` and their own Repository interfaces, without importing `pgx` or `database/sql`.
- [ ] Everyday writes consistently use `application.Command` / `CommandResult`, and queries consistently use `application.Query` / `QueryResult`.
- [ ] All calls inside callbacks use the passed-in `work` context rather than the outer `ctx`; if concurrent DB operations are needed across goroutines, each goroutine opens an independent `RequiresNew` or `uow.Detach` top-level UOW (never executing parallel SQL on the same connection in one UOW).
- [ ] No writes or external notifications requiring reliability guarantees are performed inside `OnCompleted`.
- [ ] Critical writes like payments or order creation have [Command Idempotency](idempotency.md) and `UOW_COMMIT_UNKNOWN` reconciliation planned.

**Recommended Reading Order**:
1. [Neutral Data Access & Database Selection](database.md): Implement `books/repository.go` corresponding to `BookStore` above, and learn how to stay code-neutral across PostgreSQL / MySQL / SQLite.
2. [Transaction Propagation Tutorial](../tutorials/transactions.mdx): Verify `Required` and `RequiresNew` hands-on against a real PostgreSQL instance.
3. [Assembling Reliable Event Delivery](../events/reliable-delivery.md): Learn how to hook Local Events and Outbox into the UOW completion phase.
