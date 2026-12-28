# `modules/identity/database`

Driver-neutral persistent `modules/identity.Store` supporting PostgreSQL, MySQL, and SQLite via `persistence/database.Dialect`.

- **Migrations**: `MigrationsFor(engine)` provides `4400001_identity.sql` creating `accounts`, `totp_recovery_codes`, `sessions`, `refresh_tokens`, and `security_events`.
- **Uniqueness**: Supports both `UniquenessPerTenant` and `UniquenessGlobal` via the `unique_scope` column.
- **Replay Protection**: `RotateRefresh` atomically detects reused opaque refresh tokens and revokes the entire token family and backing session.

## Username policy and upgrades

Apply **all** migrations from `MigrationsFor`, including `4930002_identity_username_policy.sql`, before opening a store. Both `NewStore` (false) and `NewStoreWithUsernameCase(ctx, db, dialect, exact)` perform a read-only check with a five-second upper bound. Missing or corrupt metadata fails with `identity.ErrUsernamePolicyInvalid`, mismatches with `identity.ErrUsernamePolicyMismatch`. Keep the same mode for every process accessing this account table. The caller owns the pool.

Use `InspectUsernameCase` on the authoritative deployment connection. Supply the existing `Uniqueness` explicitly and the desired `CaseSensitiveUsername`. Check the error, then `CanApply()`. Reports expose at most 100 restricted issue entries with tenant and account IDs. Resolve invalid names, source keys, scope drift and collisions before continuing. Run `MigrateUsernameCase` offline with the same options and the report's `Source`. The transaction checks the generation, recomputes all keys, changes only differing keys and verifies the result before and after commit.

The default limits are 100,000 accounts, 64 MiB of identifier payload and ten minutes per operation. Override `MaxAccounts` and `MaxBytes` only after sizing memory and transaction space. The payload limit excludes Go overhead. Use the schema runner's lock key and at least two database connections on PostgreSQL and MySQL. Serialize SQLite deployments in one process. Never run conversion inside an application UOW.

On `ErrUsernamePolicyStale`, re-inspect. On `ErrUsernamePolicyLimit`, adjust capacity or abort. On `uow.ErrCommitUnknown`, reconcile the generation and all keys before any retry. A post-commit error can return `Committed=true`. Keep clients offline until independently verified. See the [operations runbook](../../../docs/runbooks/operations.md). Run `go test ./modules/identity/database` and the dedicated three-engine portability suite.

Apply `4970006_identity_session_webauthn.sql` before deploying the new store. The `session_authentications` table stores a verified method and time under the tenant and session. Login writes the session, initial refresh token and method in one transaction. Existing sessions have no evidence. Deleting the session removes its evidence. `ValidateAuthSnapshot` checks account status, revision and optional session ownership and revocation with a single query.
