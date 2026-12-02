# `events/database`

Driver-neutral transactional Outbox & Inbox queue store and UOW `Resource` decorator across **PostgreSQL**, **MySQL**, and **SQLite**.

- `Resource` wraps any `uow.Resource` (`persistence/postgres`, `persistence/mysql`, `persistence/sqlite`) to drain `events/local` and flush `events/outbox` before commit.
- `Store` (`NewStore` / `NewBoundedStore`) implements both `outbox.Store` and `inbox.Store` using `*sql.DB` for worker claims/persistence and `database.Current(ctx)` for in-UOW operations (`Append`, `Lock`, `Processed`).
- `MigrationsFor(engine database.Engine) fs.FS` supplies engine-specific Outbox/Inbox DDL rooted for `migration.JoinFS`.
- Zero concrete database driver imports. For PostgreSQL-specific GUC trigger permit-slot capacity backpressure, `events/postgres` remains available unchanged.
