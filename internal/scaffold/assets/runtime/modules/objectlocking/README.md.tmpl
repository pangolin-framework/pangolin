# modules/objectlocking

`modules/objectlocking` provides WebDAV RFC 4918-style checkout edit locks across multiple HTTP requests.

- Stores only `SHA-256(token)` in `pangolin_objectlocking.locks` (migration `4960005_objectlocking.sql` across PostgreSQL `FORCE RLS`, MySQL `utf8mb4_bin`, SQLite).
- Ambient `WithToken` / `WithSystemBypass` slots are package-private and attached via `uow.AttachSlot` so `uow.Detach` and background workers never inherit request-scoped lock tokens or bypasses.
- `VerifyWrite` enforces token ownership even when the same user opens two tabs (`423 OBJECT_LOCKED`).
- `Break` requires `policy.Require` and writes a mandatory `platform/audit` record in the active writable UOW.
- Pair with `domain.Lockable` and `EntityLockWhereClause` for single-SQL atomic CAS protection, or `modules/objectversioning/objectlocking` for atomic `CheckInAndCommit`.
