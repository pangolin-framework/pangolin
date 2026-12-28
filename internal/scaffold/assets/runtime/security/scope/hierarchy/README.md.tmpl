# security/scope/hierarchy

`security/scope/hierarchy` provides two turnkey patterns for downstream custom and parallel permission-isolation scope hierarchies built on `security/scope` and `persistence/scopecatalog`.

## Mode A — Domain-Owned (`NewProvider`)

Wrap application-owned tables (e.g., `projects`, `repositories`) with `LoadNodeFunc`:

- Prefers `database.Current(ctx)` inside an active UOW to avoid SQLite single-writer deadlocks, falling back to a repeatable-read read-only transaction on `AuthorityDB`. Since `v0.11.1`, the active read-only snapshot `*sql.Tx` is propagated via `internal/readsnapshot` so nested ancestor `Parents` checks (including `modules/organization`) and `tenancy/database.Authority.Check` sharing the same `*sql.DB` and tenant reuse one connection and one consistent snapshot instead of acquiring a second pool connection.
- HMAC-signs `AuthorityRevision` over the target node's state/version/visibility/role/denies **and** the full Kahn-linearized ancestry catalog versions, states, and parent priorities — reparenting or suspending any ancestor invalidates child bindings immediately.
- Enforces `VisibilityPrivate`, `VisibilityInternal`, and opt-in read-only `VisibilityPublic` (`AnonymousScopeProvider`).
- Admits verified `apikey:` service principals automatically when `identity.KeyScope(ctx)` matches (`Exact`, `Subtree`, or `Allowlist`) without manual `scope_grants` rows.

## Mode B — Declarative (`NewDeclarativeModule` / `DeclarativeStore`)

Uses neutral `pangolin_scopes.nodes` and `pangolin_scopes.memberships` tables (migration `4960003_declarative_scopes.sql` across PostgreSQL with `FORCE RLS`, MySQL `utf8mb4_bin`, and SQLite). `UpdateParents`, `RenameSlug`, `SetVisibility`, `SetState`, `SetMembership`, and `RemoveMembership` atomically bump `pangolin.resource_scopes.version`. Archiving runs all registered `scope.UseChecker`s first.

## Testing

```powershell
go test -race -count=1 ./security/scope/hierarchy/...
```
