---
title: Neutral Data Access & Database Selection
sidebar_label: Neutral Database
description: Use the neutral persistence/database executor and Dialect so the same Application and Repository code works seamlessly across PostgreSQL, MySQL, and SQLite.
---

> **Where You Are in the Architecture**: `Application (books/service.go) →` **`[ Infrastructure Repository (persistence/database) ]`** `→ Composition Root picks concrete Adapter (PostgreSQL / MySQL / SQLite)`
>
> **Recommended Prerequisite**: Read [Using Transactions and Unit of Work](unit-of-work.md) first to understand the `BookStore` interface and `work` context defined in `books/service.go`.

## Why a "Neutral Data Access" Layer?

If a Repository hardcodes `pgx.Tx` or `*sql.DB`:
- Running local unit tests or lightweight CLI tools against in-memory SQLite becomes nearly impossible.
- Every Repository method has to manually handle different parameter placeholders across engines (PostgreSQL uses `$1, $2`, while MySQL/SQLite use `?, ?`).
- Someone can easily grab the raw `*sql.DB` by mistake and bypass UOW transactions and tenant isolation checks.

panGOlin provides a **thin, controlled neutral abstraction** in `persistence/database`:

```text
[ Application Layer ]  Knows only its own BookStore interface + uow.UnitOfWorkManager
         │
         ▼
[ Repository Layer ]   Calls only database.Current(work), database.CurrentOwner(work), and Dialect.Placeholder(n)
         │
         ▼
[ Composition Root ]   Plugs in a concrete database.Resource per environment:
                         ├─ persistence/postgres (pgxpool)
                         ├─ persistence/mysql    (go-sql-driver/mysql)
                         └─ persistence/sqlite   (modernc.org/sqlite, pure Go)
```

All three Adapters are handed to the exact same `uow.NewManager`, isolating driver types (`pgxpool`, `*sql.DB`) completely at the outermost composition root.

---

## 1. Quick Comparison of the Three Database Adapters

| Engine | Composition Package | Connection Setup | SQL Placeholders | Detailed Assembly Guide |
|---|---|---|---|---|
| **PostgreSQL** | `persistence/postgres` | `pgxpool.Pool` | `$1`, `$2` | [PostgreSQL Adapter](postgresql.md) |
| **MySQL** | `persistence/mysql` | MySQL DSN / `mysql.Config` | `?` | [MySQL Adapter](mysql.md) |
| **SQLite** | `persistence/sqlite` | File path or in-memory mode | `?` | [SQLite Adapter](sqlite.md) |

---

## 2. Complete Neutral Repository Example: `books/repository.go`

The complete file below pairs directly with `books/service.go` from the previous chapter (in the same `package books`), showing how to implement the `BookStore` interface and check database capabilities before startup with `database.Admit`.

> **Prerequisite Assumption**: The `books` table is created by your application migrations with columns `tenant_id`, `owner_scope_kind`, `owner_scope_id`, `id`, `title`, and a unique key containing the full owner and `id`.

```go
package books

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Repository is the infrastructure implementation of the BookStore interface.
// Note: The struct holds NO connection pool (*sql.DB / *pgxpool.Pool) at all!
// The transaction executor is always fetched dynamically from the ctx passed by UOW on every method call.
type Repository struct {
	dialect database.Dialect // Generates SQL parameter placeholders ($1 or ?) for the target DB engine
}

// Insert writes a book record.
func (r Repository) Insert(ctx context.Context, title string) error {
	// Step 1: Retrieve the controlled executor from the current UOW context.
	// If the caller forgot to open a UOW, opened a ReadOnly UOW, or the UOW is closed, this immediately returns an error.
	executor, err := database.Current(ctx)
	if err != nil {
		return err
	}
	// Step 2: Retrieve the full owner (TenantID, ScopeKind, ScopeID) from the trusted Scope context.
	// Never read tenant_id from an external request DTO and plug it into SQL!
	owner, err := database.CurrentOwner(ctx)
	if err != nil {
		return err
	}
	// Step 3: Use Dialect to generate placeholders so the exact same parameterized SQL runs on PostgreSQL, MySQL, and SQLite.
	query := fmt.Sprintf(
		"INSERT INTO books (tenant_id, owner_scope_kind, owner_scope_id, id, title) VALUES (%s,%s,%s,%s,%s)",
		r.dialect.Placeholder(1), r.dialect.Placeholder(2),
		r.dialect.Placeholder(3), r.dialect.Placeholder(4), r.dialect.Placeholder(5),
	)
	_, err = executor.Exec(ctx, query, owner.TenantID, owner.ScopeKind, owner.ScopeID, rand.Text(), title)
	return err
}

// GetTitle queries a book title by full owner and book ID.
func (r Repository) GetTitle(ctx context.Context, id string) (string, error) {
	executor, err := database.Current(ctx)
	if err != nil {
		return "", err
	}
	owner, err := database.CurrentOwner(ctx)
	if err != nil {
		return "", err
	}
	// Even when PostgreSQL already enforces RLS, Repository SQL explicitly includes full owner equality predicates as defense in depth;
	// when switching to MySQL/SQLite without engine RLS, this predicate is the primary isolation guarantee.
	query := fmt.Sprintf(
		"SELECT title FROM books WHERE tenant_id=%s AND owner_scope_kind=%s AND owner_scope_id=%s AND id=%s",
		r.dialect.Placeholder(1), r.dialect.Placeholder(2),
		r.dialect.Placeholder(3), r.dialect.Placeholder(4),
	)
	var title string
	err = executor.QueryRow(ctx, query, owner.TenantID, owner.ScopeKind, owner.ScopeID, id).Scan(&title)
	return title, err
}

// NewDatabaseService is a factory function for the composition root, wiring any database.Resource to UOW and Service.
func NewDatabaseService(resource database.Resource) (*Service, error) {
	if resource == nil {
		return nil, fmt.Errorf("database resource is required")
	}
	// Step 1: Pre-startup capability admission check (database.Admit).
	// Explicitly requires Serializable isolation supported by all three engines; if your app requires engine-level RLS later,
	// declare it here so unsupported databases fail at startup second 0 rather than silently downgrading.
	if err := database.Admit(resource.Capabilities(), database.Requirements{
		Isolation: uow.Serializable,
	}); err != nil {
		return nil, err
	}
	// Step 2: Create UOW Manager (SQLite composition must explicitly set DefaultIsolation: uow.Serializable;
	// if using only PostgreSQL/MySQL and omitting DefaultIsolation, it defaults to ReadCommitted).
	manager, err := uow.NewManager(resource, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		return nil, err
	}
	// Step 3: Return the wired Application Service.
	return NewService(manager, Repository{dialect: resource.Dialect()}), nil
}
```

### Section-by-Section Walkthrough: Three Key Design Causes

1. **Why doesn't `Repository` hold `*sql.DB` or `*pgxpool.Pool`?**
   If a Repository has access to the connection pool, an engineer rushing a deadline might write `r.pool.Exec(...)`, bypassing UOW and transaction management. Obtaining the executor solely via `database.Current(ctx)` structurally guarantees **not a single line of SQL can run without an active UOW**.
2. **Why call `database.CurrentOwner(ctx)` instead of letting the Service pass `tenantID` as a string parameter?**
   String parameters are easy to pass from the wrong source (for example, accidentally passing a field from an HTTP JSON body). `CurrentOwner(ctx)` only accepts the verified and bound immutable Scope, eliminating identity spoofing.
3. **Why use `database.Admit(...)` for capability checks?**
   Database engines vary dramatically in capabilities (see table below). panGOlin opposes "silently downgrading and pretending something is supported"—if an application declares it requires a specific isolation level or RLS capability that the chosen engine lacks, startup rejects it immediately.

---

## 3. Facing Engine Differences Honestly (No Silent Downgrades)

| Capability | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| **Engine-Level RLS (Row-Level Security)** | ✅ Supported (tables must still configure `FORCE RLS`) | ❌ Not provided (relies on Repository owner predicates & Schema constraints) | ❌ Not provided (relies on Repository owner predicates & Schema constraints) |
| **Engine-Level Read-Only Transactions** | ✅ Supported | ✅ Supported | ❌ No per-operation switch (UOW layer blocks declared writes) |
| **`RequiresNew` Propagation** | ✅ Independent connection & independent transaction | ✅ Independent connection & independent transaction | ⚠️ Independent connection; constrained by single writer—child writes may fail if parent holds write lock |
| **Supported Isolation Levels** | ReadCommitted / RepeatableRead / Serializable | ReadCommitted / RepeatableRead / Serializable | `Serializable` only (must be explicitly configured) |
| **Row Locking (`FOR UPDATE` / `FOR SHARE`)** | ✅ Supported (including `NOWAIT` / `SKIP LOCKED`) | ✅ Supported (MySQL 8.0+, including `NOWAIT` / `SKIP LOCKED`) | ⚠️ `Update`/`Share` rely on ReadWrite UOW serialization; `NoWait`/`SkipLocked` fail closed with `ErrCapabilityRequired` |
| **Transaction Advisory Lock (`TransactionAdvisoryLock`)** | ✅ `postgres.AdvisoryXactLock` / `TryAdvisoryXactLock` | ❌ Never faked with session-scoped `GET_LOCK` | ❌ Not provided |

:::tip[New in v0.8.2]
`v0.8.2` introduces first-class row locking and transaction-scoped advisory locks (see ADR21): `QuerySpec.Lock` and `EntitySelect[T].ForUpdate()` / `ForShare()` / `ForUpdateNoWait()` / `ForUpdateSkipLocked()` render locking clauses via `Dialect.RowLockClause` and automatically route through `QueryWrite` / `QueryRowWrite` to enforce an active `ReadWrite` UOW (`persistence/bob` also provides `bob.RowLockGuardMod`). Composition roots can require `database.Requirements{RowLockWaitOptions: true, TransactionAdvisoryLock: true}` at startup via `database.Admit`.
:::

> **v0.2.0 Three-Database Support Note**: Starting in `v0.2.0`, all 7 core platform infrastructure modules (`persistence/migration`, `tenancy/database`, `platform/audit`, `persistence/idempotency`, `events/database`, `platform/jobs/database`, and `modules/organization`) are dialect-neutral and verified live against **PostgreSQL, MySQL, and SQLite**; combined with [Entity-First design](entity-first.md), deployments switch SQL engines purely through configuration. Note that MySQL and SQLite lack native `FORCE RLS` (relying on Repository owner predicates), and `examples/bookstore` / `pangolin new` scaffolds still default to PostgreSQL assembly.

---

## 4. Fetching Executor + Scope in One Call & Error Classification

- **Fetch controlled executor and trusted Scope in one line**: Instead of calling `database.Current(ctx)` and `database.CurrentOwner(ctx)` separately, you can call `executor, owner, err := database.CurrentWithScope(ctx)` to validate and obtain `(database.Executor, scope.ScopeRef, error)` in one step.
- **Not-found and conflict checks**: Consistently use `database.IsNotFound(err)` (matching `database.ErrNoRows` / `sql.ErrNoRows`) and `database.IsConflict(err)` (matching `database.ErrConflict`) instead of matching driver-specific error types directly; the underlying driver cause is preserved for `errors.Is` / `errors.As`.
- **Always close `Rows` / `Row`**: After calling `Query` to obtain `Rows`, always `defer rows.Close()` and check `rows.Err()` after the loop; after calling `QueryRow`, always call `Scan`. Unclosed `Rows` are treated by UOW as an occupied resource (`ErrBusy`) and will prevent normal commit.
- **Connection pool lifecycle**: The pool is always owned by the composition root that created it and must only be closed after `Quiesce → Drain → UOW Cleanup` have all completed during application shutdown.

## Next Steps

Pick the assembly guide matching your project's database:
- **[PostgreSQL Adapter Assembly](postgresql.md)** (supports full RLS and all advanced platform Adapters)
- **[MySQL Adapter Assembly](mysql.md)**
- **[SQLite Adapter Assembly](sqlite.md)** (zero-install database, great for lightweight services and local integration tests)
- Optional ORM bridges: **[Bob Adapter](bob-adapter.md)** and **[Ent Adapter](ent-adapter.md)**
- Next, read **[Command Idempotency & Reconciliation](idempotency.md)** and **[Deploying Database Migrations](migrations.md)**.
