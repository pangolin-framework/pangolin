# modules/objectlocking/database

Dialect-neutral SQL persistence (`4960005_objectlocking.sql`) for `modules/objectlocking` across PostgreSQL (`FORCE RLS`), MySQL 8.4 (`utf8mb4_bin`), and SQLite.

On PostgreSQL, standalone lock lookups bind the current tenant and scope in a read-only transaction. This keeps the application role subject to FORCE RLS and prevents a live lock from appearing absent during `VerifyWrite`. Reads inside a unit of work reuse its executor.

On MySQL, takeover evaluates each field against the previous lease and updates the expiry last so the new holder and reason change together.
