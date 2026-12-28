# `modules/scim/database`

Cross-database store and migrations (`4970005_scim.sql`) for `modules/scim` supporting PostgreSQL (`FORCE RLS`), MySQL 8.4 (`utf8mb4_bin` with ASCII ID columns), and SQLite. Compiles allowlisted RFC 7644 filters through `scim.CompileFilterSQL` and `persistence/database.WhereBuilder`.

Updates and deletes match tenant, ID and expected version in one statement. A failed comparison returns `scim.ErrVersionConflict`. User deletion and deprovisioning share the caller’s transaction. Run `go test ./modules/scim/database` and the integration tests in `tests/portability`.
