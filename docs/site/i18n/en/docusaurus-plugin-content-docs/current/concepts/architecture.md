---
title: Structuring Your Application (Architecture Overview)
sidebar_label: Architecture
description: "Build a mental model for panGOlin: understand the layered responsibilities, module startup lifecycle, write request pipeline, and how to add a business module from scratch."
---

When starting with panGOlin, the hardest part is rarely a single API parameter — it is seeing **how modules, DI, Scope, UOW, and Outbox fit together**.

This page gives you the shared **architectural mental map** used across the entire documentation site. Later feature guides will point back to where each piece sits on this map.

---

## Why Does panGOlin Enforce Explicit Boundaries?

In a small Go program, putting everything in `main.go` works fine. Once a system grows to handle accounts, catalog items, orders, billing, and multi-tenancy at the same time, missing boundaries typically lead to three kinds of failure:

1. **Implicit coupling and circular dependencies**: Module A queries Module B's tables directly, so any schema refactoring breaks unrelated modules.
2. **Cross-cutting concerns scattered across handlers**: Every handler parses JWTs, checks tenants, calls `db.Begin()`, and logs audit records on its own — missing a single check creates a security hole.
3. **Global state that breaks tests and service extraction**: Storing `*pgxpool.Pool` or the "current user" in package globals causes tests to interfere with one another and prevents splitting modules out later.

panGOlin's approach can be summarized in three rules:
- **Slice first by functional module (owner), then by layer inside each module**.
- **Pass dependencies explicitly through constructors, and pass per-operation state through [`kernel/ambient`](../fundamentals/ambient-scope.md) built on an immutable `context.Context` chain** (no global `Current`, no goroutine-local storage, no reflection interceptors).
- **Communicate across modules only via public interface contracts or versioned events** — never read or write another module's private tables or internal packages directly.

---

## Mental Map 1: Project Layout and Five Responsibility Layers

As your application grows from a single file into a multi-module project, use the following layout (import panGOlin packages directly with Go `import`; do not create a `src/` directory):

```text
my-app/
  cmd/
    api/main.go             <- [Entry & Composition] Read env, wire DB/Broker, pass root module to app.Run
    worker/main.go          <- [Background Entry] Run Outbox/Inbox/Jobs workers independently
  modules/
    registry.go             <- [Module Registry] Aggregates application business modules for the root module
    books/                  <- [Module A: Books] (split by owner first)
      contracts/            <- Stable public interfaces and DTOs for other modules (created only when needed)
      domain/               <- Business entities, value objects, invariants (no DB/HTTP/runtime deps)
      application/          <- Use-case orchestration, authorization checks, UOW transaction boundaries
      infrastructure/       <- Repository port implementations, parameterized SQL, event adapters
      transport/http/       <- HTTP routes, request decoding, application calls, status code mapping
      module.go             <- ModuleMetadata, DependsOn, Configure (DI registration), and Start/Stop
    orders/                 <- [Module B: Orders] (interacts with books only via books/contracts or events)
  go.mod
```

### What Each Layer Should — and Must Never — Do

Taking "Create a Book" as an example, here are each layer's responsibilities and strict boundaries:

| Layer | Responsibilities (Do) | Strict Boundaries (Do Not) |
|---|---|---|
| **Transport (HTTP / Worker)** | Decode JSON, validate request shape, authenticate and resolve Tenant/Scope via the pipeline, invoke Application, map results or errors to HTTP status codes | Do not write SQL in handlers, do not touch business tables directly, and do not return 2xx before Commit succeeds |
| **Application (Use Case)** | Orchestrate business workflows, check operation permissions (`policy.Require`), open UOW boundaries with `application.CommandResult` / `QueryResult`, call Domain and Repository ports, publish events | Do not `import` concrete DB drivers (`pgx`/`database/sql`), do not `import` HTTP packages (`net/http`) |
| **Domain** | Maintain Entities, Value Objects, and business invariants (e.g., non-empty title, state transition rules) | Depend only on the Go standard library and thin shared primitives; never touch DB, network, config, or framework runtime |
| **Infrastructure** | Implement Domain/Application Repository ports (executing parameterized SQL via `database.Current(ctx)`), implement external service clients | Do not call `pool.Begin()` directly to bypass UOW, do not retain `work` contexts beyond the scope |
| **Composition Root (`cmd/` + `module.go`)** | Choose concrete DB/auth adapters, declare the module dependency graph (`DependsOn`), register DI constructors, set timeouts and startup checks | Do not put business decision logic into startup wiring |

> **Starting small?** You do not need five directories on day one. As shown in the [Greeting Application Tutorial](../tutorials/greeting-application.mdx), start in a single `main.go` and split into layers and modules naturally once business rules, databases, or additional modules are needed.

---

## Mental Map 2: Application Startup and Graceful Shutdown Lifecycle

When `main.go` calls `app.Run(ctx, rootModule, opts...)`, the runtime does **not** run all phases for one module before moving to the next — instead, **all modules advance through each phase together**:

```text
app.Run(ctx, rootModule, opts...)
  │
  ├─ [1. Plan DAG]          Collect modules along DependsOn(); reject duplicates, cycles, missing deps, version mismatches
  │                         Topological sort into startup levels (stable alphabetical tie-break within each level)
  │
  ├─ [2. Configure Phases]  All modules PreConfigure ──▶ All Configure ──▶ All PostConfigure
  │                         (Declare defaults and register DI constructors only; services are not resolved yet)
  │
  ├─ [3. Seal & Verify]     Merge config (defaults < file < env < CLI) and validate required fields
  │                         Seal DI container (catch missing deps, cycles, Singleton capturing Operation scopes)
  │                         Run StartupChecks (e.g., DB schema compatibility and Scope Provider checks)
  │
  ├─ [4. Sequential Start]  Call Start(ctx, rt) in dependency order (dependencies first)
  │                         Once all succeed, app enters Ready state and begins serving traffic
  │
  ▼  On Ctrl+C / SIGTERM (ctx canceled)
  │
  ├─ [5. Graceful Shutdown] Quiesce (stop accepting new requests / claiming new jobs)
  │                         ──▶ Drain (wait up to DrainTimeout for in-flight requests)
  │                         ──▶ Call Stop in reverse startup order (business modules first, DB/Broker last)
  │                         ──▶ Run DI Cleanup hooks in reverse order
```

**Why configure everything, seal together, and only then start?**
Because before opening a single connection or listening on any port, the framework catches missing configuration, DI dependency cycles, and cross-module visibility violations all at once — **fail cleanly at second 0 rather than running a half-initialized service**.

---

## Mental Map 3: Full Execution Pipeline for a Write Request

Once modules are running, here is how a real HTTP write request (such as `POST /books`) flows through panGOlin's safeguards:

```text
Incoming HTTP Write Request (e.g., POST /books)
  │
  ▼
[1. Trace / Timeout]        Start OpenTelemetry Span and overall request deadline
  ▼
[2. Authenticate]           CredentialExtractor + identity.Pipeline verify JWT / Session
                            (401 on failure; answers only "who are you?")
  ▼
[3. Resolve Tenant]         Compare token claims with candidate header; verify active eligibility with Authority
                            (403 on cross-tenant or revoked access; headers are always untrusted hints!)
  ▼
[4. Resolve / Bind Scope]   Attach immutable ScopeRef (TenantID, Kind, ID) to context
  ▼
[5. Entry Policy]           Check entry-level permissions (default deny; explicit User deny wins)
  ▼
[6. Decode / Validate]      Decode request DTO and validate inputs (400 immediately; do not waste a DB connection)
  ▼
[7. Open UOW (Command)]     Re-verify authority revision ──▶ begin writable tx ──▶ set transaction-local RLS
  │   ├─ [7a. Resource Policy] If authorization depends on record state (e.g., owner-only), load and check
  │   ├─ [7b. Domain & Repo]   Execute domain logic and write via database.Current(work)
  │   └─ [7c. Local / Outbox]  Enqueue local events; write reliable cross-process events to Outbox in the same tx
  ▼
[8. Completion & Commit]    Flush ──▶ drain Local Events ──▶ single Commit
                            (Proceed only after Commit is confirmed! Unknown outcomes return UOW_COMMIT_UNKNOWN)
  ▼
[9. Serialize & 2xx]        Write HTTP response (background Worker asynchronously dispatches Outbox)
```

> **Architectural invariant**: No step in this pipeline may be skipped or reordered. Never write a request-body `tenant_id` into the database, never return `201 Created` before Commit succeeds, and never publish directly to NATS before the transaction commits.

---

## How to Add a Business Module to Your Project (6-Step Checklist)

When you are ready to build your first real business module in panGOlin (for example `orders`), follow this sequence:

1. **Write Domain and invariants first** (`modules/orders/domain/`): define structs, constructor validation rules, and your `Repository` interface (port) with zero framework DB imports.
2. **Write Application Use Cases** (`modules/orders/application/`): accept `uow.UnitOfWorkManager` and `domain.Repository` via constructors, wrap transaction boundaries with `application.CommandResult` (writes) and `application.QueryResult` (reads), and guard sensitive operations with `policy.Require`.
3. **Implement the Infrastructure Repository** (`modules/orders/infrastructure/`): implement `domain.Repository`, always obtain the controlled executor from the callback's `work` context via `database.Current(work)` and `database.CurrentOwner(work)` for parameterized SQL, and write the corresponding SQL migrations (including tenant/owner predicates and unique keys).
4. **Attach the Transport entry point** (`modules/orders/transport/http/`): use the `transport/http` pipeline for authentication, tenant resolution, and decoding before calling the Application service.
5. **Package as a panGOlin Module** (`modules/orders/module.go`): implement `ModuleMetadata()`, `DependsOn()`, and register constructors in `Configure`; only if another module needs to call your service, place the interface in `modules/orders/contracts/` and call `b.Services().Export(...)`.
6. **Wire into the Root Module and verify**: register `module.Of[orders.Module]()` via `modules/registry.go` (maintained automatically by `pangolin module add` in CLI-generated projects), then run `go test ./...` and startup checks.

---

## Inspect a Complete Working Reference

To see these five layers implemented in real Go code right away, open the built-in `examples/bookstore` sample and read it in this order:

1. `examples/bookstore/domain/book.go` — pure domain rules with zero external dependencies.
2. `examples/bookstore/application/books.go` — how `CommandResult` / `QueryResult` coordinate repositories and Outbox events.
3. `examples/bookstore/infrastructure/` — how repositories obtain the controlled executor from UOW.
4. `examples/bookstore/transport/http/books.go` — how HTTP requests pass authentication and tenant isolation before calling Application.
5. `examples/bookstore/bootstrap/` — how all components are assembled into modules and the host.

## Next Steps

- Just finished the quickstart? Build **[Building a Configurable Greeting Service](../tutorials/greeting-application.mdx)** to try modules, DI, and configuration hands-on.
- Ready to dive into the core mechanisms? Read **[Modules](../fundamentals/modules.md)** -> **[Dependency Injection](../fundamentals/dependency-injection.mdx)** -> **[Ambient Scope](../fundamentals/ambient-scope.md)** -> **[Transactions and Unit of Work](../data/unit-of-work.md)**.

Follow an HTTP request through the use case and domain rules to the receipt write in [bookstore checkout](../domain/checkout.mdx).
