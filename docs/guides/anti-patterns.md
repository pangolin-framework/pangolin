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

## 7. Hardcoding Dynamic Authorization Inside `ScopeProvider.Authorize`

- **Anti-pattern**: Writing custom `if repo.Push { return nil }` branches inside `ScopeProvider.Authorize` or `hierarchy.ProviderConfig.AuthorizeFunc` for Git Forge, K8s, or IAM integrations.
- **Why it breaks**: Silently bypasses `*policy.GrantAuthorizer`, local `User`/`Tenant`/`System` Deny overrides, `RoleTemplateStore` tenant customization, parent-permission inheritance, `EffectivePermissions`, and API key delegation ceilings.
- **Correct approach**: Follow the 4-tier authorization ladder: (1) `security/scope/external` + `policy.RoleResolver` + `RoleTemplateStore` -> `*policy.GrantAuthorizer` (preferred), (2) `policy.RuleEvaluator`/`BatchRuleEvaluator` or `modules/decisions/policy` (CEL/DMN), (3) `policy.ResourcePolicy` for row ownership, (4) `CustomAuthorizeEscapeHatch` (last resort, requires `CustomAuthorizeReason`, logs a warning, and still enforces `identity.CheckDelegation` and `Restrictions`). Scaffold with `pangolin module add <name> --preset scope --kind <kind> --parent tenant --authority external`.
- **Guardrail**: Non-blocking advisory `archguard.CheckAuthzDesign` (`AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY` via `pangolin check` / `pangolin doctor`, exit `0` by default unless `strictAuthzDesign: true`).

## 8. Unbounded Offset Pagination, Unbound Cursors & Reverse `persistence -> application/paging` Imports

- **Anti-pattern**: Passing raw client `offset` without an upper bound, issuing cursors that do not bind tenant/scope/filter dimensions, or importing `application/paging` inside `persistence/*`.
- **Why it breaks**: Deep unbounded offsets cause quadratic DB scans; unbound cursors allow cross-tenant or cross-filter replay; importing `application/paging` inside `persistence/*` inverts layer dependencies.
- **Correct approach**: Normalize requests through `application/paging` (`Config.Normalize`, `DefaultMaxOffset`, `paging.NewBinding()`), translate bounds explicitly into `persistence/database` (`WhereBuilder.KeysetAfter` / `EntitySelect.After`), and decode HTTP query DTOs with `transport/http.ParsePageRequest` / `DecodeQuery[Req]` / `TypedQueryEndpoint[Req, Res]`.
- **Guardrail**: `archguard` and `scripts/contracts.py` enforce `PAGING_CONTRACT_PURITY`, `PERSISTENCE_NO_APPLICATION_IMPORT`, and `AUTHZ_ENDPOINT_REQUIRES_POLICY` (covering `TypedQueryEndpoint`).
