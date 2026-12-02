# panGOlin Anti-Patterns & AI Guardrail Guide

This guide lists high-frequency mistakes made by developers and AI coding agents in Go modular monoliths, why panGOlin rejects them, and the sanctioned alternative. Many of these rules are enforced automatically at test time by [`tools/archguard`](../../tools/archguard/README.md).

## 1. Bypassing Unit of Work with Raw DB Pools or Manual Transactions

- **Anti-pattern**: Calling `sql.Open`, `pgxpool.New`, `db.BeginTx`, or `resource.Pool().Query(...)` inside business repositories or handlers.
- **Why it breaks**: Skips `uow.Manager` lifecycle, read-only guards, PostgreSQL transaction-local `FORCE RLS` bindings, outbox atomicity, and cleanup timeouts.
- **Correct approach**: Wrap the use case in `uow.UnitOfWorkManager.Within(ctx, opts, fn)` and obtain the guarded executor via `database.Current(ctx)`.
- **Guardrail**: `archguard` rules `UOW_NO_RAW_DB_OPEN` and `UOW_NO_BYPASS`.

## 2. Trusting DTO Tenant/Scope Fields as Trusted Owner

- **Anti-pattern**: Reading `req.TenantID` or `req.OrganizationID` from JSON input and writing it directly into `WHERE tenant_id = $1`.
- **Why it breaks**: Allows horizontal privilege escalation across tenants or scopes.
- **Correct approach**: Always resolve the owner from the trusted context binding via `database.CurrentOwner(ctx)` or validate hints with `database.ResolveOwner(ctx, hint)`. Use `database.QuerySpec` or `persistence/bob.ContextualOwnerMod` so every query binds the trusted owner automatically.

## 3. Trying to Disable Tenant/Scope Isolation via `persistence/datafilter`

- **Anti-pattern**: Calling `datafilter.Disable[scope.ScopeRef](ctx, fn)` (or trying to toggle tenant/scope boundaries) to perform cross-tenant queries.
- **Why it breaks**: Tenant and resource Scope isolation are security boundaries enforced by `CurrentOwner` + PostgreSQL `FORCE RLS`, not business filters. `datafilter` fails closed with `ErrProtectedFilter`.
- **Correct approach**: Use an explicit, audited host/system authorization path and re-bind a controlled `scope.ScopeRef` (for example via `persistence/seed.Runner` for multi-tenant seeding).

## 4. Zero-Value Optimistic Concurrency Overwrites

- **Anti-pattern**: Initializing entity `Version` to `0` or accepting `expectedVersion == 0` in `UPDATE ... WHERE version = $N`.
- **Why it breaks**: Uninitialized Go structs default `int64` to `0`, silently matching newly inserted `version = 0` rows and overwriting concurrent updates.
- **Correct approach**: Embed `domain.Versioned`, initialize with `domain.StampNewVersion(&e.Versioned)` (starts at `1`), and use `domain.ValidateExpectedVersion` / `QuerySpec.BuildOptimisticUpdate`, which reject `expected <= 0`.

## 5. Raw SQL Queries Escaping `SoftDelete` Filters

- **Anti-pattern**: Hand-writing `SELECT ... FROM books WHERE tenant_id = $1` without `deleted_at IS NULL`.
- **Why it breaks**: Soft-deleted rows silently leak into user-facing queries.
- **Correct approach**: Use `database.QuerySpec` (with `SoftDeleteColumn: "deleted_at"`) or `persistence/bob.ContextualSoftDeleteMod`. For rare administrative raw SQL queries, add an auditable comment `//archguard:allow-soft-delete-escape reason=...`.
- **Guardrail**: `archguard` rule `DATAFILTER_SOFT_DELETE_ESCAPE`.

## 6. Importing Infrastructure or Transport in `domain` / `application`

- **Anti-pattern**: Importing `database/sql`, `pgx`, or `net/http` inside `domain/` packages, or concrete DB drivers inside `application/`.
- **Correct approach**: Keep `domain` pure (stdlib + `domain` mixins). Keep `application` dependent only on domain/port interfaces and `persistence/uow`.
- **Guardrail**: `archguard` rules `LAYER_DOMAIN_PURITY` and `LAYER_APPLICATION_BOUNDARY`.
