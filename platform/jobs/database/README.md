# `platform/jobs/database`

Driver-neutral durable background job queue store across **PostgreSQL**, **MySQL**, and **SQLite**.

- `Store` (`NewStore`) implements `jobs.Store` (`Claim`, `Finish`, `Cancelled`, `Release`) plus UOW-scoped `Enqueue`, `Cancel`, `Replay` (with same-transaction `audit.NewRecorder(dialect)`), `Purge`, and `Stats`.
- `MigrationsFor(engine database.Engine) fs.FS` supplies engine-specific `4000001_jobs.sql` migrations rooted for `migration.JoinFS`.
- On MySQL 8.4, stop writers before installing Jobs on an existing catalog. The default runner applies `4000000` before `4000001` to match an existing `utf8mb4_bin` scope key. The original migration owns the `jobs_due` index. Keep the original ledger and checksums.
- Zero concrete database driver imports. For PostgreSQL-specific GUC trigger permit-slot capacity backpressure, `platform/jobs/postgres` remains available unchanged.
