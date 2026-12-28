---
title: MySQL Adapter Assembly
sidebar_label: MySQL
description: Wire go-sql-driver/mysql and neutral database.Resource at the composition root, and understand MySQL's capability boundaries and isolation responsibilities without engine RLS.
---

> **Where You Are in the Architecture**: `Composition Root (composition/mysql.go)` **`[ mysql.Open → database.Resource ]`** `→ Pass to uow.NewManager`
>
> **Recommended Prerequisite**: Read [Neutral Data Access & Database Selection](database.md) first and have `books/repository.go` and `NewDatabaseService` ready.

When your project must target an existing MySQL database, `persistence/mysql` (backed by `go-sql-driver/mysql`) implements the same `database.Resource` contract as PostgreSQL, so your Application and neutral Repository code do not need to change at all.

---

## 1. Create a MySQL Resource at the Composition Root

The complete file below can be placed in your application's `composition/mysql.go` (`dsn` must come from trusted startup configuration or a secret service):

```go
package composition

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
)

// OpenMySQLResource creates a MySQL connection pool and returns a neutral database.Resource and cleanup function.
func OpenMySQLResource(ctx context.Context, dsn string) (database.Resource, func() error, error) {
	// Step 1: Open the MySQL Adapter (MaxOpen must be >= 2 to support nested RequiresNew transactions).
	resource, err := mysql.Open(mysql.Config{DSN: dsn, MaxOpen: 4})
	if err != nil {
		return nil, nil, err
	}
	// Step 2: Verify reachability before startup; close the pool immediately on failure and preserve both errors.
	if err = resource.Pool().PingContext(ctx); err != nil {
		return nil, nil, errors.Join(err, resource.Pool().Close())
	}
	return resource, resource.Pool().Close, nil
}
```

> **Already have an existing `*sql.DB`?** If an existing project already creates `*sql.DB`, wrap it directly with `mysql.Wrap(db)` to get a `database.Resource`; the original creator still owns closing the pool and must close it only after application Drain and UOW cleanup finish.

---

## 2. MySQL Capabilities & Isolation Responsibilities

### Supported Features
- Isolation levels: `uow.ReadCommitted`, `uow.RepeatableRead`, `uow.Serializable`.
- Engine-level read-only transactions (`ReadOnly`) and independent connections for `RequiresNew`.
- `Dialect.Placeholder(n)` automatically generates `?`, with no engine branching needed in Repositories.

### Boundaries to Watch (Core Differences from PostgreSQL)

1. **No Engine-Level RLS**: MySQL does not provide PostgreSQL's Row-Level Security. Data isolation therefore **relies entirely on**:
   - Every Repository SQL statement using `database.CurrentOwner(ctx)` to supply full `tenant_id`, `owner_scope_kind`, and `owner_scope_id` predicates.
   - Table schemas defining composite unique keys and composite foreign keys that include the full owner.
   - If the application calls `database.Admit` at startup explicitly requiring engine RLS, MySQL honestly refuses startup rather than faking support.
2. **Advanced Platform Adapters Not Yet Ported to MySQL**: The framework's full Bookstore, Organization governance, Audit, Outbox/Inbox, and persistent Jobs still use PostgreSQL-specific SQL/Migrations—**do not assume swapping the DSN makes them supported**. See [Feature Compatibility](../reference/compatibility.md) for details.

---

## 3. Common Runtime Reminders

- Same as PostgreSQL: one UOW binds one connection, so **parallel SQL inside the same UOW is forbidden** (for concurrent operations across goroutines, open independent UOWs via `RequiresNew` or `uow.Detach`); `QueryRow` must call `Scan`; multi-row `Rows` must call `Close()` and check `rows.Err()`.
- When receiving `uow.ErrCommitUnknown`, never unconditionally retry the write—reconcile using the operation identifier or [Idempotency](idempotency.md).

## Next Steps

- Looking for a zero-install lightweight option? Read **[SQLite Adapter Assembly](sqlite.md)**.
- Want to verify the support matrix across features and databases? Check **[Feature Compatibility](../reference/compatibility.md)**.
