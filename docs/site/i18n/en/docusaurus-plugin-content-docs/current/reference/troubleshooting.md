---
title: Troubleshooting
sidebar_label: Troubleshooting
description: Fast diagnostic reference organized by Environment & Setup -> Modules & DI -> Transactions & UOW -> Security & Tenancy -> Events & Jobs, covering symptoms, root causes, and fixes.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

This guide collects the most common error messages and stumbling blocks teams encounter when adopting panGOlin. Use the search bar in the top-right corner to jump straight to an error code (such as `UOW_BUSY`, `SCOPE_KIND_UNSUPPORTED`, or `missing provider`).

---

## 1. Installation and Environment Setup

### `go get` or `go mod tidy` fails to download packages
- **Cause**: Terminal is not inside the `hello-pangolin` project directory, Go version is older than `1.27.4`, or local network / `GOPROXY` cannot reach the module proxy or GitHub.
- **Fix**: Run `go version` and `go env GOPROXY` to inspect your environment, then follow [Installation](../getting-started/installation.md) and run `go get github.com/pangolin-framework/pangolin@v0.10.0` inside the project directory.

### `no Go files` or dependencies disappear after `go mod tidy`
- **Cause**: Running `go mod tidy` before creating any `.go` files causes Go to prune unreferenced `require` lines.
- **Fix**: Create `main.go` first per the [Quickstart](../getting-started/quickstart.mdx), then run `go mod tidy`.

### Program output does not change after setting `APP_NAME`
- **Cause**: Environment variables only apply to the terminal session where they were set, or the command was executed from the wrong directory (pre-built package samples must be run inside `examples/basics`).
- **Fix**: Set the variable and run in the **same terminal session**:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:APP_NAME = 'Reader'
go run .
Remove-Item Env:APP_NAME
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
APP_NAME=Reader go run .
```

</TabItem>
</Tabs>

---

## 2. Module Assembly and Dependency Injection (DI)

### Startup fails with `missing provider X`
- **Cause**: No visible module provides type `X`. Two common reasons:
  1. You forgot to call `module.AddSingleton` / `AddTransient` / `AddOperation` for a concrete type in its owning module's `Configure`.
  2. For a cross-module interface contract, either the **contract owner** forgot to call `b.Services().Export(...)`, or the consuming module's `DependsOn()` does not **directly** depend on that owner.
- **Fix**: Verify the owner's `Export` call and the consumer's `DependsOn()` list (see [Dependency Injection](../fundamentals/dependency-injection.mdx)).

### Startup fails with `constructors must return concrete values`
- **Cause**: A constructor passed to `Add` / `AddSingleton` returns an interface (e.g., `func New() contracts.Catalog`) instead of a concrete type.
- **Fix**: Change the constructor to return a concrete type (such as `*Service`); expose contracts via `Export` in the owning module or explicitly contribute them from another module with `module.As(contract)`.

---

## 3. Transactions and Unit of Work (UOW)

### An inner service failed, I caught `if err != nil`, so why did the outer transaction still fail to commit?
- **Cause**: The default `Required` propagation shares a single root transaction. Once an inner step fails, the root transaction is irreversibly marked **rollback-only** to prevent partial writes from committing.
- **Fix**: If the steps belong to one atomic business operation, return the error so the entire operation rolls back; if the sub-step truly must commit independently without affecting the main flow, use `Propagation: uow.RequiresNew` (see [Unit of Work & Transactions](../data/unit-of-work.md)).

### Received `UOW_COMMIT_UNKNOWN`
- **Cause**: The database connection dropped or timed out while acknowledging `Commit`, making it impossible to verify whether the changes persisted.
- **Fix**: **Never retry the write with a new key!** Keep the original idempotency key / operation ID and open a new authorized read-only UOW to query the outcome per [Command Idempotency & Reconciliation](../data/idempotency.md) (note: finding no record still does not prove the original commit rolled back).

### `RequiresNew` times out, hangs, or cannot see rows just written by the parent transaction
- **Cause**: `RequiresNew` acquires an independent connection and transaction (via the `kernel/ambient` Copy-on-Write chain without locking or mutating the parent view)—it is **not a Savepoint**, so it cannot see uncommitted parent writes. If the connection pool is too small (e.g., `MaxOpen < 2` or parallel `RequiresNew` calls exceed pool capacity) or it contends on the same row lock as the parent, it will wait until timeout. Also never pass a child context into a parent Executor object (which returns `UOW_SCOPE_MISMATCH`).
- **Fix**: Ensure adequate connection pool capacity, avoid updating the same locked row in both parent and child, always use each execution flow's own `work` context, and set reasonable short timeouts.

### Received `UOW_BUSY`, `UOW_CLOSED`, or `UOW_RESOURCE_MISMATCH`
- **`UOW_BUSY`**: Multiple goroutines issued SQL concurrently on the **same UOW (same connection)** without opening a new scope, or a previous `Query` forgot `rows.Close()` / `QueryRow` forgot `Scan`. -> Run SQL sequentially within one UOW and close all cursors; for concurrent DB work across goroutines, open an independent UOW and connection per goroutine via `RequiresNew` (waiting for completion before the parent callback exits) or `uow.Detach(work)`.
- **`UOW_CLOSED`**: The callback's `work` context escaped outside `Within` (for example, a background goroutine continued using it after the parent callback returned). -> For in-request parallelism, wait with a `WaitGroup`; for background work outliving the request, use `uow.Detach` in an independent flow or enqueue via Outbox/Jobs.
- **`UOW_RESOURCE_MISMATCH`**: A single root transaction mixed two different database resource keys. -> panGOlin does not promise cross-DB atomic commits; split into separate operations or coordinate via Outbox.

---

## 4. Bookstore Environment, Authentication, and Multi-Tenancy

### Bookstore demo environment fails to start or tables are missing
- **Cause**: Docker Engine is not running, local ports (`15542` / `14322` / `18180` / `18181`) are occupied, or initialization has not been run yet.
- **Fix**: Check container status first; stop your API/Worker processes and restart per [Bookstore Tutorial](../tutorials/bookstore.md#1-prepare-demo-services) (existing book records are preserved; do not reset the entire Docker Engine):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pwsh ./examples/bookstore/scripts/demo.ps1 status
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml ps
```

</TabItem>
</Tabs>

### API returns `400`, `401`, or `403`
- **`400 SCOPE_KIND_UNSUPPORTED`**: The default `tenant-only` Bookstore only accepts the `tenant` kind and never silently downgrades other kinds to `tenant`.
- **`401 UNAUTHENTICATED`**: Missing `Authorization: Bearer ...` header or the local demo token's 5-minute TTL expired -> Re-authenticate to obtain a fresh token.
- **`403 PERMISSION_DENIED`**: Candidate `X-Tenant-ID` header mismatches the signed-in identity (cross-tenant attempt), or required permission is missing (including explicit user deny).

---

## 5. Events, Background Jobs, and Capacity Backpressure

### Book creation returned 201, but background data did not update (or SignalR never received a push)
- **Cause**: Background worker is not running, NATS `stream` / `subject` / `worker tenants` settings mismatch, or a `--realtime` generated project was started without launching a separate Outbox worker.
- **Fix**: Verify the worker terminal is running with matching settings (broker ACK does not mean consumer completion); for SignalR projects, confirm an `outbox.NewWorker` wired with `jetstream.Route` is running (see [SignalR Realtime Notifications](../platform/realtime.md)).

### Received `JOB_CAPACITY_EXCEEDED` or `EVENT_CAPACITY_EXCEEDED` (HTTP 429)
- **Cause**: The database-backed bounded queue reached its hard limit (including terminal records within retention), triggering fail-closed backpressure to protect the database.
- **Fix**: Callers should keep the original idempotency key and retry with backoff; operators should inspect `pending`/`dead` counts, DB pool health, and `Retention`, clearing downstream bottlenecks first so the backlog drains (never delete records prematurely while still inside the redelivery deduplication window; see [Capacity, Shutdown, and Recovery](../platform/operations.md)).

### Jobs stay stuck in `pending` or repeatedly fail into `dead`
- **Cause**: `DueAt` is in the future, `Deadline` already expired, payload schema mismatch, active service grant or Scope Provider failure, or the original user for a delegated job had their access revoked.
- **Fix**: Resolve the underlying issue first, then manually run `Replay` only for `dead` jobs still within `Deadline` inside an authorized UOW for the current owner (writing an audit record in the same transaction). If `Deadline` has passed, reconcile first and create a new operation (see [Persistent Background Jobs](../platform/jobs.md)).
