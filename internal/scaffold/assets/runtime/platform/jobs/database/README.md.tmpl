# `platform/jobs/database`

Driver-neutral durable background job queue store across **PostgreSQL**, **MySQL**, and **SQLite**.

- `Store` (`NewStore`) implements `jobs.Store` (`Claim`, `Finish`, `Cancelled`, `Release`) plus UOW-scoped `Enqueue`, `Cancel`, `Replay` (with same-transaction `audit.NewRecorder(dialect)`), `Purge`, and `Stats`.
- `MigrationsFor(engine database.Engine) fs.FS` supplies engine-specific `4000001_jobs.sql` migrations rooted for `migration.JoinFS`.
- Zero concrete database driver imports. For PostgreSQL-specific GUC trigger permit-slot capacity backpressure, `platform/jobs/postgres` remains available unchanged.
