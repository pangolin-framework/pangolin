# platform/lock/postgres

PostgreSQL session advisory lock implementation of `platform/lock.Locker`. Each lease holds a dedicated `*sql.Conn` with deterministic length-prefixed SHA-256 64-bit advisory lock keys, TTL enforcement, session liveness check on `Renew`, and optional DB-backed monotonic fencing (`TableFencing`). The default atomic counter is per-instance only; multi-node stale-write protection MUST inject `WithFencingSource(TableFencing(...))`.
