# persistence/scopecatalog

`persistence/scopecatalog` provides dialect-neutral, Unit-of-Work-participating helpers for managing entries in `pangolin.resource_scopes` across PostgreSQL, MySQL 8.4, and SQLite.

## Responsibilities

- `Register`, `RegisterWithState`, `Ensure`: register custom `scope.ScopeRef` entries inside the caller's active writable UOW so rollbacks leave zero catalog rows.
- `SetState`, `BumpVersion`: atomically update lifecycle state and monotonically increment `version` (triggering downstream `AuthorityRevision` and cache invalidation on reparent, suspend, or archive).
- `GetStateVersion`, `GetStateVersionWithDB`: read state and version while preferring `database.Current(ctx)` to prevent SQLite single-writer deadlocks.
- `ListKinds`: return distinct registered kinds for startup `scope.Inventory` checks.
- `MigrationsFor`: embeds PostgreSQL migration `4960001_scope_authority_open_catalog.sql`, granting `pangolin_scope_authority` (when present) read-only access to custom kinds in `pangolin.resource_scopes`.

## Constraints & Errors

- Rejects invalid or wildcard `ScopeRef` via `scope.Validate` and rejects cross-tenant mismatches against `scope.Current(ctx)`.
- Requires an active writable UOW for mutations (`uow.Check(ctx, true)`).
- Maps unique violations to `ErrConflict` and missing rows to `ErrNotFound`.

## Testing

```powershell
go test -count=1 ./persistence/scopecatalog/...
```
