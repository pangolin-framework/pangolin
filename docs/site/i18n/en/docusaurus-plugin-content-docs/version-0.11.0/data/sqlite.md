---
title: SQLite Adapter Assembly
sidebar_label: SQLite
description: Wire pure-Go SQLite (file or in-memory mode) at the composition root, and understand the mandatory Serializable requirement and single-writer constraint.
---

> **Where You Are in the Architecture**: `Composition Root (composition/sqlite.go)` **`[ sqlite.Open → database.Resource ]`** `→ Pass to uow.NewManager (explicit Serializable)`
>
> **Recommended Prerequisite**: Read [Neutral Data Access & Database Selection](database.md) first and have `books/repository.go` and `NewDatabaseService` ready.

`persistence/sqlite` uses the pure-Go `modernc.org/sqlite` driver under the hood—**no database server installation and no CGO required**. It is ideal for standalone CLI tools, edge nodes, or fast local integration tests while keeping the full panGOlin UOW and neutral Repository design.

---

## 1. Create an SQLite Resource at the Composition Root

The complete file below can be placed in your application's `composition/sqlite.go` (the database file path must come from trusted startup configuration, never directly from external request parameters):

```go
package composition

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

// OpenSQLiteResource opens a file-backed SQLite database and returns a neutral database.Resource and cleanup function.
// Example path: "./data/app.db"; to use an in-memory database for tests, set Memory: true in Config.
func OpenSQLiteResource(ctx context.Context, path string) (database.Resource, func() error, error) {
	// Step 1: Open the SQLite Adapter; the framework automatically enables foreign key checks on every connection (PRAGMA foreign_keys = ON).
	resource, err := sqlite.Open(sqlite.Config{Path: path, MaxOpen: 4})
	if err != nil {
		return nil, nil, err
	}
	// Step 2: Verify before startup that the file is readable/writable and responds normally to queries.
	if err = resource.Pool().PingContext(ctx); err != nil {
		return nil, nil, errors.Join(err, resource.Pool().Close())
	}
	return resource, resource.Pool().Close, nil
}
```

> **In-Memory Mode Reminder**: Setting `sqlite.Config{Memory: true}` creates a pure in-memory SQLite database, but data lifetime is tied to the connection pool lifecycle—**it is suitable only for short-lived tests, never for cross-process or durable storage**.

---

## 2. 3 Important SQLite Characteristics You Must Know

1. **Must Explicitly Set `DefaultIsolation: uow.Serializable`**
   - SQLite transaction isolation is inherently `Serializable`. panGOlin refuses to silently convert isolation levels—if you omit `uow.Serializable` in `uow.DefaultOptions` (or specify `ReadCommitted` / `RepeatableRead` in a `Within` call), `Begin` fails immediately.
   - `NewDatabaseService` in the previous chapter [Neutral Data Access](database.md) shows the proper configuration.
2. **`RequiresNew` and the Single-Writer Lock Constraint**
   - `Required` joins the same root transaction as expected; `RequiresNew` opens a second connection and an independent transaction (a committed child does not roll back with the parent).
   - However, because SQLite allows only one writer at a time, **if the parent transaction already holds a write lock and an inner `RequiresNew` attempts to write, it will fail with lock contention**. panGOlin reports the error faithfully without silently downgrading to a Savepoint or retrying implicitly.
3. **No Engine-Level RLS or Engine Read-Only Transactions**
   - SQLite read-only protection is enforced by the UOW layer blocking declared write operations; data isolation relies on Repositories including `database.CurrentOwner(ctx)` predicates plus composite unique and foreign key constraints on tables (the Adapter enables foreign key checks automatically on every connection).
   - Likewise, the framework's full Bookstore, Organization governance, Audit, Outbox/Inbox, and Jobs remain PostgreSQL-specific Adapters. See [Feature Compatibility](../reference/compatibility.md).

---

## 3. Common Runtime Reminders

- Consistent with other engines: `QueryRow` must call `Scan`; multi-row `Rows` must call `Close()` and check `rows.Err()`; parallel SQL inside a single UOW (single connection) is forbidden (concurrent reads can be performed across goroutines by opening independent `RequiresNew` or `uow.Detach` UOWs sharing the same stateless Repository; concurrent writes remain bound by SQLite's single-writer constraint).
- Multi-tenant eligibility checks and Permission checks are still enforced by entry points and application policies—switching to SQLite never relaxes them.

## Next Steps

- Ready to learn how to guard against duplicate charges and handle `UOW_COMMIT_UNKNOWN`? Proceed to **[Command Idempotency & Reconciliation](idempotency.md)**.
