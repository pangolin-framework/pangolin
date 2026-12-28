---
title: Modules
sidebar_label: Modules
description: Understand how panGOlin uses compile-time Module structs and a typed dependency graph (DAG) to define business boundaries and automatically plan startup and shutdown order.
---

> **Where You Are in the Architecture**: **`[ Module Boundaries & Dependency Graph (Module DAG) ]`** `→ Configuration & DI Registration → Ordered Start → Ready → Reverse-Order Stop`
>
> **Prerequisites**: Complete [Your First Application](../getting-started/quickstart.mdx) and review the [Architecture Overview](../concepts/architecture.md) first.

## Why Use Feature Modules?

In Go projects without a module abstraction, as business logic grows, teams often stuff all initialization logic into `cmd/api/main.go`:

- `main.go` quickly balloons to thousands of lines, forcing developers to manually sequence "connect DB first, then build Repo, then Service A, then Service B, then HTTP"—one mistake causes a nil pointer panic.
- On shutdown, reverse-order teardown is easily forgotten (for example, the underlying DB connection pool gets closed by `defer pool.Close()` while HTTP is still serving active requests).
- Team members can freely `import` each other's internal structs across packages, eventually turning the monolith into a tightly coupled big ball of mud.

panGOlin's **Module** solves all three problems with minimal syntactic overhead:
1. **Explicit Ownership**: Each business domain (such as `books`, `orders`, or `billing`) has its own Module struct responsible for declaring its default settings, DI services, and startup/shutdown work.
2. **Compile-Time Dependency Graph (DAG)**: Modules declare their dependencies using Go generic type references `module.Of[T]()`. Before startup, panGOlin automatically performs a topological sort and rejects duplicate names, cycles, missing dependencies, and version mismatches.
3. **Cross-Module Visibility Isolation**: Each module can only see the services it registered itself and the contracts explicitly `Export`ed by its direct dependencies—there is no implicit global access.

---

## Core Mental Model: Automatic Graph Closure from the Root Module

When using root composition (`app.Run(ctx, root)`), you **do not** need to manually maintain a massive slice of modules. Simply pass the top-level root module to `app.Run`, and the loader expands the entire Directed Acyclic Graph (DAG) along `DependsOn()`:

```text
                [ app (Root Module) ]
                 /                 \
                ▼                   ▼
          [ catalog ]           [ pricing ]
                 \                 /
                  ▼               ▼
                 [      store      ]    ◀── Shared by two modules, but planned, started, and stopped only once!

Startup order (bottom-up): Layer 0 [store] ──▶ Layer 1 [catalog, pricing] ──▶ Layer 2 [app]
Shutdown order (top-down): app ──▶ pricing ──▶ catalog ──▶ store
```

Modules within the same layer are deterministically sorted by module name, ensuring completely predictable startup ordering across Windows, Linux, CI, and production environments.

---

## 1. Defining a Standard Module

A module is just a plain Go struct. It only needs to provide its identity (name and version); all other lifecycle methods are **optional** (omit what you do not need):

```go title="internal/books/module.go"
package books

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

type Module struct{}

// Step 1: Provide the module's unique name and semantic version (used for deduplication, topological sorting, and version compatibility checks).
func (m *Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "books", Version: "0.1.0"}
}

// Step 2 (optional): Declare default configuration and register service constructors during Configure.
func (m *Module) Configure(b module.RootBuilder) error {
	return b.SetDefault("books.page_size", "20")
}

// Step 3 (optional): Run startup logic after all modules have finished configuration and the DI container is sealed.
func (m *Module) Start(ctx context.Context, rt module.Runtime) error {
	fmt.Println("Books module is ready")
	return nil
}

// Step 4 (optional): Stop work owned by this module during graceful shutdown (executed in reverse order).
func (m *Module) Stop(ctx context.Context, rt module.Runtime) error {
	fmt.Println("Books module stopped")
	return nil
}
```

> **Shorthand Tip**: If a module struct does not need custom logic to compute metadata dynamically, you can embed `module.Base` directly (as shown in [Your First Application](../getting-started/quickstart.mdx): `&helloModule{Base: module.Base{Name: "hello", Version: "0.1.0"}}`) instead of writing `ModuleMetadata()` by hand.

---

## 2. Declaring Module Dependencies and Version Constraints

When `books` must wait for an underlying `storage` module to finish configuration and startup before running, implement `DependsOn() []module.Ref`:

```go title="Declaring Typed Dependencies and Version Constraints"
func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{
		// module.Of[T]() references the target module directly by Go type:
		// - Typos fail at compile time instead of runtime
		// - Requires("=0.1.0") optionally declares a version compatibility constraint
		module.Of[storage.Module]().Requires("=0.1.0"),
	}
}
```

Before startup, the loader strictly checks for four error conditions and immediately refuses to start if any occur (without running `Configure` or `Start` on any module):
- **Duplicate Module Names**: Two distinct modules declare the same `Name`.
- **Missing Dependency**: A declared dependency does not exist or was not included in the graph.
- **Cyclic Dependency**: For example, A depends on B and B depends on A (forcing you to extract shared contracts into a separate module C).
- **Incompatible Version**: The target module's `Version` does not satisfy the `Requires(...)` constraint.

For a complete multi-module startup/shutdown example, see **[Application Startup & Shutdown](application-startup.mdx)**; for a full runnable example featuring cross-module interface contracts, run `examples/moduleapp` in the framework repository (detailed in **[Dependency Injection](dependency-injection.mdx)**).

---

## 3. Five Lifecycle Phases: Where Should Your Code Go?

Pay special attention to panGOlin's **all-modules-per-phase progression rule**: the runtime runs `PreConfigure` for **all** modules first, then `Configure` for all modules, then `PostConfigure` for all modules, seals the DI container, and only then runs `Start` in dependency order—it **never** runs a single module end-to-end before moving to the next.

| Lifecycle Phase | Timing & Order | What You Should Do ✅ | What Not to Do ❌ |
|---|---|---|---|
| `PreConfigure(b)` | Runs across all modules before `Configure` | Declare foundational defaults and pre-registrations that other modules need to read or override in `Configure` | Do not resolve services before sealing |
| `Configure(b)` | Main registration phase across all modules | **90% of registrations belong here**: `b.SetDefault(...)`, `module.AddSingleton` / `AddTransient` / `AddOperation`, `b.Services().Export(...)` | Do not open network connections, spawn goroutines, or retain `b.Services()` for later use |
| `PostConfigure(b)` | After all `Configure` calls finish | Final adjustments that override or bind earlier module registrations (e.g., `Replace`, `Bind`) | Do not put routine business service registrations here |
| `Start(ctx, rt)` | After DI sealing and `StartupChecks` pass, **in dependency order** (foundational first) | Resolve services via `module.Resolve[T]`, start HTTP listeners, start background workers | Do not go back and mutate config or register new services in `Start` |
| `Stop(ctx, rt)` | After receiving stop signal and draining, **in reverse order** (top-level first) | Stop goroutines or listeners that the module itself started in `Start` | If a service constructor already returned a `Cleanup` function, the container handles it automatically—**do not close the same resource twice** |

---

## 4. Common Pitfalls

- **Pitfall 1: Creating a Module for every small directory**
  A Module represents a **business domain or independent infrastructure boundary** (such as `books`, `orders`, `organization`, or `postgres`), not every Go package. Inside a single business module, `domain`, `application`, `infrastructure`, and `transport` share the same Module.
- **Pitfall 2: Expecting dynamic plugin hot-swapping**
  panGOlin intentionally supports only **explicit compile-time registration**, not runtime dynamic module loading. This guarantees that the full dependency graph, type contracts, and permission capabilities are statically verified at second zero of startup.
- **Pitfall 3: Forgetting to declare `RequiredScopeKinds`**
  If your business module requires organization-level isolation (such as `org.organization`), declare the required Scope Kinds on the module so the runtime verifies before startup that the corresponding Scope Provider is installed (see [Resource Scopes & Organization](../security/resource-scopes.md)).

---

## Next Steps

Now that you know how to partition your system into modules, read **[Dependency Injection (DI)](dependency-injection.mdx)** to learn how module constructors automatically inject dependencies and how modules safely share services via `contracts` and `Export`.

See how [bookstore checkout](../domain/checkout.mdx) uses `DependsOn` to connect the HTTP and checkout modules and limit access to exported contracts.
