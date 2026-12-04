# platform/lock/postgres

PostgreSQL session advisory lock implementation of `platform/lock.Locker`. Each lease holds a dedicated `*sql.Conn` with deterministic FNV-1a 64-bit advisory lock keys, TTL enforcement, session liveness check on `Renew`, and optional DB-backed monotonic fencing (`TableFencing`).
