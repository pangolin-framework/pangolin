---
title: Ambient Scope
sidebar_label: Ambient Scope
description: Understand how panGOlin replaces GLS with kernel/ambient's immutable Copy-on-Write nested chains for concurrent isolation, explicit context propagation, and anti-forgery security boundaries.
---

> **Where You Are in the Architecture**: `HTTP / Worker Entry →` **`[ kernel/ambient: Immutable Ambient Scope Chains over context.Context ]`** `→ Identity / Tenant / ScopeBinding / UOW / Executor / Telemetry`
>
> **Prerequisites**: Read [Structuring Your Application](../concepts/architecture.md) and [Dependency Injection](dependency-injection.mdx) first.

## Why Ambient Scope?

In enterprise modular applications, many cross-cutting concerns must flow naturally down the call chain of a single request or background operation:

- Authenticated identity (`security/identity`) and tenant eligibility (`tenancy`)
- Immutable resource ownership bindings (`ScopeBinding` from `security/scope`)
- Current Unit of Work view (`persistence/uow`) and controlled database executors (`persistence/database`, `persistence/postgres`)
- Transaction-bound local/outbox event queues (`events/local`, `events/outbox`) and tracing identifiers (`observability`)

Passing all of these manually as business method parameters clutters every Domain and Application signature with `*sql.Tx`, `TenantID`, and `OutboxQueue` noise. Conversely, stuffing them into global variables or thread-local storage immediately causes cross-request contamination, flaky tests, and data races.

panGOlin provides a unified foundational primitive in **`kernel/ambient`**—**`ambient.Var[T]`** (depending solely on Go's standard library `context` package, with zero internal framework dependencies)—to converge all cross-cutting ambient state into one consistent, verifiable, immutable model.

---

## Structural Comparison with Implicit Runtime Flow Models (e.g., `AsyncLocal<T>`)

In languages and frameworks with runtime ambient propagation (such as designs using `AsyncLocal<T>` to manage tenants, units of work, or user identities), the core value is that each logical async flow maintains an isolated Copy-on-Write state chain without interfering with siblings or parents. `kernel/ambient`'s `ambient.Var[T]` provides the same immutable isolation properties structurally while adhering strictly to Go's explicit passing idioms:

| Design Aspect | Implicit Execution Flow Models (e.g., `AsyncLocal<T>`) | panGOlin (`kernel/ambient` — `ambient.Var[T]`) |
|---|---|---|
| **Carrier** | Flows implicitly through the language runtime across async continuations | Passed explicitly via Go's standard `context.Context` |
| **Nested Override Model** | Copies execution context on write (Copy-on-Write) and restores outer value on scope exit | Immutable singly linked `frame[T]{value, present, outer, depth}` (Copy-on-Write); returning from a function leaves the caller's `ctx` untouched |
| **Concurrent Branch Isolation** | Multiple async branches open independent child scopes from one parent without mutating the parent | Multiple goroutines call `With` / `Clear` / `RequiresNew` concurrently from one parent `ctx` with **zero shared mutable state and zero counters**, eliminating lock contention |
| **Detaching / Clearing Scope** | Clears the current logical flow's slot to start a clean branch | `v.Clear(ctx)` pushes a cleared sentinel frame (`Current=false`, `Depth=0`) without affecting any parent `ctx` |
| **Anti-Forgery Boundary** | Restricts writes via internal accessors | Each `Var[T]` holds a unique non-zero-sized unexported pointer key; packages keep `Var[T]` **package-private** so external callers cannot forge values |

---

## Why panGOlin Strictly Forbids GLS (Goroutine-Local Storage)

Go deliberately omits built-in GLS like Java's `ThreadLocal` or .NET's `AsyncLocal`. While workarounds exist that parse `runtime.Stack` for a goroutine ID and look up a global `sync.Map`, panGOlin explicitly forbids them:

1. **Fragile & Breaks Go Compatibility Guarantees**: Depending on internal runtime layouts or stack trace text formatting can break on any Go upgrade, and every lookup incurs lock contention or overhead.
2. **Hidden Data Flow & Lifecycle Leaks**: Newly spawned goroutines do not inherit implicit GLS or tear it down with cancellation signals, easily causing memory leaks from forgotten cleanups or silent reads of an empty tenant.
3. **Explicit `context.Context` Is Idiomatic Go**: `context.Context` unifies cancellation, deadlines, and immutable value chains. Building Ambient Scope on top of `context.Context` keeps every permission, tenant, and transaction transition completely transparent during code review and static analysis.

---

## Anti-Forgery Security: Package-Private `ambient.Var[T]` and Sealed `ambient.Slot`

Many Go projects store security values with `context.WithValue(ctx, "tenant_id", ...)`, creating two hazards: **string key collisions** and **arbitrary overwriting of security state by external code**.

`kernel/ambient` eliminates both classes of bugs with two mechanisms:

1. **Unique Pointer Keys + Package-Private Declarations**: Every call to `ambient.New[T]()` allocates a unique, non-zero-sized unexported `slotKey[T]` pointer (ensuring the Go runtime never coalesces zero-sized object addresses). Each owning package declares `var bindingVar = ambient.New[ScopeBinding]()` unexported and writes to it only through verified public APIs (such as `scope.Registry.Bind`). No external code or DTO can forge a value and bypass authorization.
2. **Sealed `ambient.Slot` Clearing Contract**: When lifecycle boundaries (such as `uow.Detach` or `uow.RequiresNew`) need to clear transaction-bound resource slots (`database` / `postgres` Executors, Local / Outbox queues), those resource packages register their `*ambient.Var[T]` via `uow.AttachSlot(ctx, executorVar)`. Because the `ambient.Slot` interface includes an unexported marker method, **only a genuine `*ambient.Var[T]` can implement it**—meaning `uow.Detach` can only perform controlled `Clear` operations and never accepts arbitrary context-rewriting callbacks.

---

## `kernel/ambient` API Quick Reference & Example

```go
package myfeature

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

// Declare as package-private so only controlled APIs in this package can read or write it.
var correlationVar = ambient.New[string]()

func WithCorrelation(ctx context.Context, id string) context.Context {
	return correlationVar.With(ctx, id)
}

func CurrentCorrelation(ctx context.Context) (string, bool) {
	return correlationVar.Current(ctx)
}

func RunWithOverride(ctx context.Context, subID string) (int, error) {
	// ScopeResult derives a new ctx for the callback; because ctx is immutable, the outer value remains intact on return or panic.
	return ambient.ScopeResult(correlationVar, ctx, subID, func(inner context.Context) (int, error) {
		cur, _ := correlationVar.Current(inner) // subID
		outer, _ := correlationVar.Outer(inner) // original value before call (if any)
		depth := correlationVar.Depth(inner)    // nesting depth
		_, _ = cur, outer
		return depth, nil
	})
}

func DetachCorrelation(ctx context.Context) context.Context {
	// Clear creates a cleared frame (Current=false, Depth=0) without modifying any parent ctx.
	return correlationVar.Clear(ctx)
}
```

### API Behavior Summary

| Method | Behavior | `ctx == nil` Edge Case |
|---|---|---|
| `ambient.New[T]()` | Creates a `*Var[T]` with a unique unexported pointer key | — |
| `v.Current(ctx)` | Returns the active value and presence flag (distinguishes an explicitly stored zero value from unset/cleared) | Returns `(zero, false)` |
| `v.Outer(ctx)` | Returns the immediately enclosing active value outside the current frame | Returns `(zero, false)` |
| `v.Depth(ctx)` | Returns the current active nesting depth (`0` when unset or cleared) | Returns `0` |
| `v.With(ctx, val)` | Copy-on-Write pushes a new immutable frame without mutating the parent `ctx` | Starts a new chain parented at `context.Background()` |
| `v.Clear(ctx)` | Inserts a cleared sentinel hiding outer values without mutating the parent `ctx`; subsequent `With` restarts at depth `1` | Returns `context.Background()` |
| `v.Scope(ctx, val, fn)` | Runs `fn` with `v.With(ctx, val)` | Same as `With`; returns `nil` when `fn == nil` |
| `ambient.ScopeResult(v, ctx, val, fn)` | Generic `Scope` returning `(R, error)` directly | Same as `With`; returns `(zero, nil)` when `fn == nil` |

---

## Core Framework Slots Built on `kernel/ambient`

The following core panGOlin packages uniformly use package-private `ambient.Var[T]`:

- `security/identity`: Authenticated Principal and authentication method metadata
- `tenancy`: Verified active Tenant identity
- `security/scope`: `ScopeBinding` and `ScopeAdmitter`
- `persistence/uow`: Current UOW view (`*view`), controlled completion markers, and attached resource slot list
- `persistence/database` & `persistence/postgres`: Controlled database Executors (bound via `uow.AttachSlot`, automatically cleared and isolated on `uow.Detach` and `RequiresNew`)
- `events/local` & `events/outbox`: Transaction-bound local event queue / dispatch depth and Outbox queue (isolated identically)
- `observability`: `Telemetry`, Operation ID, Message metadata, and SQL query trace finalizers
- `modules/organization`: Private schema name override

## Next Steps

- See how `kernel/ambient` enables **[Transactions & Unit of Work (UOW)](../data/unit-of-work.md)** to safely support concurrent `RequiresNew` and `uow.Detach`.
- Learn how **[Authentication](../security/authentication.md)** and **[Resource Scopes](../security/resource-scopes.md)** layer together to construct unforgeable operation contexts.
