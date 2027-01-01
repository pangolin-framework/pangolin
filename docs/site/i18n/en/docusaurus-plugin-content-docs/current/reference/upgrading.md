---
title: Version Selection & Safe Upgrade Guide
sidebar_label: Upgrading
description: How to pin panGOlin dependency versions, standard pre-upgrade checks, and safely upgrading generated projects with pangolin upgrade.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Where You Are in the Architecture**: `Version Governance & Maintenance` **`[ Pin Release Tag -> Preview Upgrade Impact (upgrade plan) -> Backup & Migrate -> Verify & Rollback Plan ]`**

This guide tracks **panGOlin v0.12.0-dev** (latest released stable version: **`v0.11.1`**; released `v0.11.0`, `v0.10.0`, `v0.9.2`, `v0.9.1`, `v0.8.5`, `v0.8.3`, `v0.8.2`, `v0.8.1`, `v0.7.1`, `v0.6.0`, `v0.5.1`, `v0.4.0`, `v0.3.0`, `v0.2.0`, and `v0.1.0` snapshots remain frozen in the version dropdown; `v0.7.0` and `v0.9.0` are retracted and superseded by `v0.7.1` and `v0.9.1`+ respectively). When future versions are released, historical docs and code samples are frozen and preserved.

---

## Upgrading from `v0.11.1` to `v0.12.0-dev` (Preview: Decisions, WebAuthn/Passkeys, SCIM 2.0, Secrets Builder, Mode C External Authz & Paging DTOs)

:::tip[New in v0.12.0-dev]
`v0.12.0-dev` builds on `v0.11.1` across five pillars: (1) decision and rule engines (`modules/decisions`, `modules/decisions/cel`, `modules/decisions/stateful`, `modules/decisions/ai`, `modules/workflow/cel`); (2) WebAuthn/Passkeys (`modules/identity/webauthn`) and SCIM 2.0 (`modules/scim`); (3) reorderable `config.Builder`, multi-source `SecretStore`, and pure-Go `kernel/config/oskeyring`; (4) dynamic & external authorization Mode C (ADR28, `security/scope/external`, `modules/externalcred`, `modules/decisions/policy`); and (5) unified paging contracts, keyset SQL, and typed query DTOs (ADR29, `application/paging`, `TypedQueryEndpoint`). Existing `workflow.StepSpec` and `identity.Session` struct shapes and comparability are preserved via separate `ConditionalDefinitionSpec` / `ConditionalStepSpec` / `ConditionalDefinitionStore` and `SessionAuthenticationStore` contracts. **No `v0.12.0` release tag has been published yet; production projects should stay pinned to `@v0.11.1`.**
:::

1. **Additive migrations (`4970001`–`4970006` and `4980001`–`4980003`, apply only for enabled modules)**:
   - `4970001_decisions.sql` (`modules/decisions/database`, 3 engines)
   - `4970002_decisions_cel.sql` (`modules/decisions/cel/database`, 3 engines)
   - `4970003_decisions_stateful.sql` (`modules/decisions/stateful/database`, 3 engines)
   - `4970004_identity_webauthn.sql` (`modules/identity/webauthn/database`, 3 engines)
   - `4970005_scim.sql` (`modules/scim/database`, 3 engines)
   - `4970006_identity_session_webauthn.sql` (`modules/identity/database`, 3 engines; adds `session_authentications` for atomic method evidence)
   - `4980001_policy_role_templates.sql` (`security/policy/database`, 3 engines; 3-layer role template overrides)
   - `4980002_externalcred.sql` (`modules/externalcred/database`, 3 engines; non-OIDC S256 PKCE OAuth2 & machine credential vault)
   - Apply `4980003_oauth_generations.sql` before upgrading all replicas together. Restart pending authorizations. Custom PKCE stores must implement `OAuthFlowStore`. Account revocation, connection changes and recreation under the same ID invalidate earlier callbacks. The service checks revisions before exchange and again at persistence. Omit `expires_in` or supply a positive whole number of seconds within the supported duration range.
2. **Reorderable configuration, multi-source secrets & `oskeyring`**:
   - Keeps the backward-compatible 5-layer `config.NewLoader` (`defaults < file < secrets < environment < cli`) and adds reorderable `config.Builder` + `app.WithConfigBuilder` (mutually exclusive with `app.Sources`).
   - Adds stdlib-only `SecretStore` providers (`MapStore`, `ChainStore`, `RouterStore`, `DirStore`, `UserSecretsStore`, `KeyPerFileProvider`) and pure-Go CGO-free `kernel/config/oskeyring` (Windows 2560-byte cap; headless Linux returns `ErrUnavailable`), paired with [`pangolin secrets`](cli-secrets.md). See [Configuration Builder & Multi-Source Secrets](../fundamentals/secrets.md).
3. **Dynamic & external authorization (Mode C, ADR28)**:
   - Adds `security/scope/external` (pre-UOW prefetch signed into `ScopeBinding.AuthorityRevision` via HMAC-SHA256, no snapshot refresh inside a UOW), `policy.RoleResolver` / `RuleEvaluator` / `BatchRuleEvaluator` / `RoleTemplateStore`, `modules/externalcred` (`keyring.PurposeExternalCred`), and `modules/decisions/policy` (`RestrictOnly: true`, `Undetermined` fails closed).
   - Adds `pangolin module add <name> --preset scope --kind <KIND> --parent <PARENT> --authority external`; `pangolin check` and `pangolin doctor` run non-blocking `archguard.CheckAuthzDesign` (opt into enforcement via `"strictAuthzDesign": true` in `pangolin.json`). See [Dynamic & External Authorization](../security/dynamic-and-external-authorization.md).
4. **Unified paging contracts & typed query DTOs (ADR29)**:
   - Adds stdlib-only `application/paging` (`PAGING_CONTRACT_PURITY`), `persistence/database` `WhereBuilder.KeysetAfter` / `EntitySelect.After` (`PERSISTENCE_NO_APPLICATION_IMPORT`), `transport/http` `DecodeQuery` / `TypedQueryEndpoint` (`AUTHZ_ENDPOINT_REQUIRES_POLICY`), and automatic OpenAPI 3.1 DTO schema compilation in `VersionedRouter`.
   - Adds optional `Paged*Store` interfaces (keeping existing Store contracts intact) across `modules/identity`, `modules/filemanagement`, `modules/objectversioning`, `security/policy`, and `platform/features`; `--preset crud` scaffolds a full paged DTO vertical slice. See [Unified Paging & Typed Query DTOs](../data/paging-and-dto.md).
5. **Authentication cache contract & self-healing behavior**:
   - Custom `identity.Store` and `apikey.Store` wrappers must forward `AuthSnapshotValidator` / `KeySnapshotValidator`; otherwise `NewService` logs a warning and disables caching (direct store reads).
   - Positive cache hits still execute one lightweight `SELECT 1` live check (`ValidateAuthSnapshot` / `KeySnapshotCurrent`) so cross-instance revocation takes effect immediately even if a writer loses cache connectivity.
   - When both epoch deletion and replacement fail, `modules/internal/authcache.Guard` queues missed keys (capped at 4096) and temporarily bypasses the cache; once the backend recovers, `BypassOrRecover` single-flight flushes pending invalidations and resumes caching automatically (permanently bypassing only if the cap is exceeded to bound memory).
   - Zero-value `kernel/cache.Key` marshals as JSON `null` and top-level `null` unmarshals as a no-op to stay compatible with optional struct fields.
6. **Lifecycle, hook & query hardening**:
   - `identity.Service.ActivateAccountSystem` strictly transitions `StateSuspended -> StateActive` (idempotent on `StateActive`, rejecting `StatePending` and `StateRejected` with `ErrInvalid` so approval queues cannot be bypassed). SCIM `CreateUser` explicitly sets `InitialState: identity.StateActive`.
   - All `identity.Config.OnSessionRevoked` and `apikey.Config.OnRevoked` callbacks defer via `uow.AfterCommit`; `apikey/database.Store.RevokeCreatorBoundByUser` uses a write-locked re-read loop with conditional `secret_hash` updates so every revoked row is returned for cache invalidation and hooks even under concurrent creation or rotation.
   - `oidcserver.Server.RevokeSubjectGrants` maintains encrypted active-subject indexes in the existing Store (`O(K)` steady-state lookups with zero SQL migrations; enabled on first client/DCR creation for new tenants, boundedly backfilled during `RevokeSubjectGrants` for legacy tenants, and purged of orphaned entries by `Cleanup`).
   - `persistence/database.WhereBuilder.Not` appends `1 = 0` for `nil` or empty groups so omitted negated predicates fail closed.

---

## Upgrading from `v0.11.0` to `v0.11.1` (Authority Snapshot Reuse & Single-Tenant Cache Hotfix)

:::tip[New in v0.11.1]
`v0.11.1` is a hotfix release on `main` (`v0.11.0`) fixing two defects: (1) `security/scope/hierarchy` held two `AuthorityDB` connections simultaneously when resolving outside an active UOW, causing pool deadlocks and torn reads (now reuses one read-only `*sql.Tx` snapshot via `internal/readsnapshot` across `modules/organization` and `tenancy/database.Authority.Check`); (2) `kernel/cache.NewKey` rejected partition `"host"`, colliding with default single-tenant `tenancy.DefaultHostTenantID` (`"host"`) (now separated via an unexported `host bool` flag, keeping `:t:host:` and `:h:` disjoint). **Zero database migration changes and zero new third-party dependencies.**
:::

1. **Upgrade root and optional sub-modules** (only install/bump the sub-modules you use):
   ```sh
   go get github.com/pangolin-framework/pangolin@v0.11.1
   # Optional sub-modules (matching v0.11.1 tags):
   # modules/ai/openai, modules/identity/oidc, modules/mcp, modules/oidcserver,
   # persistence/bob, persistence/ent, platform/blob/s3, platform/cache/redis,
   # platform/tabular/excel
   ```
2. **CLI-generated projects**: Install `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` and run `pangolin upgrade` from the project root per [Runtime Upgrade](cli-upgrade.md).
3. **Compatibility & migrations**: No database migrations are required; `tenancy.DefaultHostTenantID` remains `"host"` with full backward compatibility. Full notes: [v0.11.1 release notes](https://github.com/pangolin-framework/pangolin/blob/v0.11.1/docs/release-notes/0.11.1.md).

---

## Upgrading from `v0.10.0` to `v0.11.0` (Enterprise Compliance, Collaboration, Distributed Cache & Ops Control Plane)

:::tip[New in v0.11.0]
`v0.11.0` builds on `v0.10.0` with declarative custom scope hierarchies (`security/scope/hierarchy`, `persistence/scopecatalog`, `--preset scope`), PII field encryption & audit diffs (`security/pii`, `platform/audit`), object metadata/edit locks/share links v2, mail & in-app notifications, file management & tabular I/O (`platform/tabular` + isolated `platform/tabular/excel`), approvals & dynamic workflows, Host/Events/Jobs HTTP control planes, and the unified distributed cache port `kernel/cache` (ADR27, 12 hot-path caches, `platform/cache.NewScoped`, `platform/cache/redis.Module`, and `platform/settings.ResolveTenant`). **Zero new third-party dependencies in root `go.mod` and zero historical migration edits.**
:::

1. **Upgrade root and optional sub-modules** (only install/bump the sub-modules you use; `.xlsx` streaming I/O is isolated in `platform/tabular/excel`):
   ```sh
   go get github.com/pangolin-framework/pangolin@v0.11.1
   # Optional sub-modules (matching v0.11.1 tags):
   # modules/ai/openai, modules/identity/oidc, modules/mcp, modules/oidcserver,
   # persistence/bob, persistence/ent, platform/blob/s3, platform/cache/redis,
   # platform/tabular/excel
   ```
2. **CLI-generated projects**: Install `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` and run `pangolin upgrade` from the project root per [Runtime Upgrade](cli-upgrade.md).
3. **Additive migrations (`4959999` PG/MySQL and `4960001`–`4960018`, apply only for enabled modules)**:
   - `4960001_scope_authority_open_catalog.sql` (`persistence/scopecatalog`, PostgreSQL only)
   - `4960002_aiworkspace_ancestry_rls.sql` (`modules/aiworkspace/database`, PostgreSQL only)
   - `4960003_declarative_scopes.sql` (`security/scope/hierarchy/database`, 3 engines)
   - `4960004_objectmetadata.sql` (`modules/objectmetadata/database`, 3 engines)
   - `4960005_objectlocking.sql` (`modules/objectlocking/database`, 3 engines)
   - `4960006_sharelink_v2.sql` (`modules/sharelink/database`, 3 engines)
   - `4960007_notification.sql` (`modules/notification/database`, 3 engines)
   - `4960008_filemanagement.sql`, `4960015_filemanagement_scoped_parent.sql`, `4959999_filemanagement_recover_parents.sql` (PG/MySQL), `4960017_filemanagement_recover_parents.sql` (SQLite)
   - `4960009_workflow_dynamic.sql` (`modules/workflow/database`, 3 engines)
   - `4960010_approval.sql`, `4960014_approval_stage_round.sql`, `4960018_approval_pending_rounds.sql` (`modules/approval/database`, 3 engines)
   - `4960011_tenantmanagement.sql` (`modules/tenantmanagement/database`, 3 engines)
   - `4960012_jobs_cron_control.sql`, `4960013_jobs_cron_owner_controls.sql`, `4960016_jobs_cron_backfill.sql` (`platform/jobs/database`, 3 engines)
4. **Cache, control plane & migration notes**:
   - New optional HTTP control planes & middleware: `modules/tenantmanagement/http` (`Host-only`), `events/http` (dead-letter replay with trace validation), `platform/jobs/http` (UOW cancel/replay & Cron controls), and `modules/sharelink/http` short-code endpoints plus `SuspendMiddleware()`.
   - Multi-instance deployments should mount `platform/cache/redis.Module` and set `cache.require_distributed=true`; external updates to `pangolin_security.tenant_memberships` must call `tenancy.InvalidateTenantMembership`.
   - Unbackfilled or tampered dev-era Cron migrations fail closed with `migration.ErrIncompatible`.
   - Full notes: [v0.11.0 release notes](https://github.com/pangolin-framework/pangolin/blob/v0.11.0/docs/release-notes/0.11.0.md).

---

## Upgrading from `v0.9.2` to `v0.10.0` (AI Iron Cage, Scope DAG SPI, Dual-Mode PG RLS, `pangolintest` & Network Boundaries)

:::tip[New in v0.10.0]
`v0.10.0` includes all `v0.9.2` `modules/pubkeyauth` fixes and delivers the AI anti-bypass and permission-based authorization iron cage (`tools/archguard` + `pangolin check` + `--preset crud` + `modules/books/`), custom/parallel scope hierarchy core SPI, dual-mode PostgreSQL RLS (`enforced | app_only` + `reconcile-rls`), the public `pangolintest` harness, optional `kernel/uid`, CORS/CSRF/multi-mode API versioning/SSE/streaming endpoints, `platform/httpclient` + RFC 8693 token exchange, and the tri-locale Capability & Package Catalog. **Zero new third-party dependencies in root `go.mod`, zero historical `.sql` edits, and zero new database migrations.**
:::

1. **Upgrade root and optional sub-modules**: Follow the **Upgrading from `v0.11.0` to `v0.11.1`** section above to install `v0.11.1` packages and CLI.
2. **CLI-generated projects**: Use the `v0.11.1` CLI above and run `pangolin upgrade` from the project root per [Runtime Upgrade](cli-upgrade.md) (`upgrade runtime` automatically syncs `AGENTS.md`, `CLAUDE.md`, `.github/copilot-instructions.md`, and `.cursor/rules/pangolin.mdc`).
3. **Configuration & behavior checks**:
   - Existing PostgreSQL deployments stay on `database.postgres.rls_mode = enforced` (`FORCE RLS` + three-role separation) by default; opt into `PANGOLIN_POSTGRES_RLS_MODE=app_only` only for single-owner managed PostgreSQL or strangler-fig migrations.
   - `pangolin module add <name> --preset crud --depends persistence,authorization` is now supported; update any test asserting `--preset crud` fails to assert an unknown preset (e.g. `--preset unknown`).
   - New scaffolds place the starter module in `modules/books/` without hardcoded `CHECK(scope_kind='tenant')`.
   - Full notes: [v0.10.0 release notes](https://github.com/pangolin-framework/pangolin/blob/v0.10.0/docs/release-notes/0.10.0.md).

---

## Upgrading from `v0.9.1` to `v0.9.2` (`pubkeyauth` Live Owner Account Liveness Fix)

:::tip[New in v0.9.2]
`v0.9.2` is a security hotfix on `main` closing the defect where suspended or inactive accounts could still pass `modules/pubkeyauth` device-key verification, issue challenges, or complete enrollment/rotation flows (deprecated `modules/deviceauth`, retired in `v0.6.0`, is explicitly excluded). **Zero database migrations and zero new third-party dependencies.**
:::

1. **Upgrade root and optional sub-modules**: Follow the **Upgrading from `v0.11.0` to `v0.11.1`** section above to install `v0.11.1` packages and CLI.
2. **CLI-generated projects**: Use the `v0.11.1` CLI above and follow [Runtime Upgrade](cli-upgrade.md) (`pangolin upgrade`).
3. **Required configuration update (`modules/pubkeyauth` fail-closed)**:
   - `pubkeyauth.Config.Accounts` (`pubkeyauth.AccountChecker`) is now **required by default**: `NewService` returns `ErrAccountCheckerRequired` for untyped `nil` or typed-nil values.
   - `*modules/identity.Service` directly satisfies `AccountChecker` via `CheckAccountActive(ctx, tenantID, accountID) error` — pass `Accounts: idSvc` with zero wrapper or cross-module import. Optionally set `Membership: scopeRegistry` to revalidate `Key.Scope` admission.
   - Use `pubkeyauth.WithoutAccountCheck()` only when no local account authority exists or in isolated protocol unit tests (empty or untrimmed owner IDs are still rejected).
   ```go
   svc, err := pubkeyauth.NewService(pubkeyauth.Config{
       Store:      store,
       Accounts:   idSvc,         // *identity.Service directly satisfies AccountChecker
       Membership: scopeRegistry, // optional: revalidates Key.Scope membership
   })
   ```
4. **Verification ordering, error mapping, and offboarding**:
   - Verification order is fixed: `!key.Revoked` -> Ed25519 signature (prevents unauthenticated status probing) -> live `Accounts` (and optional `Membership`) check -> `ConsumeChallenge` (never updates `last_used_at` on rejection).
   - `Verify` (`security/identity.Verifier`) maps inactive owners to `secid.ErrUnauthenticated`, while preserving `ErrAuthorityUnavailable` (and `scope.ErrAuthorityUnavailable`) on authority outages.
   - `authorizeUserScope` requires a non-empty trimmed `PrincipalUser` even when `authz != nil`.
   - New `Service.RevokeOwnerKeys(ctx, authz, owner, reason) (int, error)` revokes all active keys for an owner without altering `pubkeyauth.Store`.
   - Full notes: [v0.9.2 release notes](https://github.com/pangolin-framework/pangolin/blob/v0.9.2/docs/release-notes/0.9.2.md).

---

## Upgrading from `v0.8.5` to `v0.9.1` (Superseding & Retracting `v0.9.0`)

:::tip[New in v0.9.1]
`v0.9.1` supersedes `v0.9.0` (declaring `retract v0.9.0` in the root `go.mod` and all 8 publishable sub-modules after two `design/` filenames containing ideographic comma punctuation broke Go module zip creation on `go get @v0.9.0`, and adding end-to-end real `go get` verification across CI, pre-push, and release workflows). It delivers the complete `v0.9` capability set: Nested UOW and immutable `domain.ValueObject` (ADR22), the optional headless `modules/oidcserver` sub-module (ADR23), optional `kernel/options` and HTTP middleware assembly (ADR24), optional MVC/Pages/static/views/webassets (ADR25), the four-tier isolated AI Agent/tools/workspace/multi-org MCP stack (ADR26), the `persistence/ent` sub-module, and downstream adoption hardening. Root `go.mod` adds zero new third-party packages (`filippo.io/edwards25519 v1.2.0` was promoted from indirect to direct) and existing modules require zero forced migration.
:::

1. **Upgrade root and optional sub-modules**: Follow the **Upgrading from `v0.11.0` to `v0.11.1`** section above to install `v0.11.1` packages and CLI (never use retracted `v0.9.0`).
2. **Additive tri-engine migrations** (apply only for enabled modules):
   - `4930002_identity_username_policy.sql` (`modules/identity/database`; `CaseSensitiveUsername` defaults to `false`—reconcile offline before enabling)
   - `4940001_oidc_records.sql` (`modules/oidcserver/database`, optional)
   - `4950001_aitools_approvals.sql` (`modules/aitools/database`, optional)
   - `4950002_aiagent.sql` (`modules/aiagent/database`, optional)
   - `4950003_aiworkspace.sql` (`modules/aiworkspace/database`, optional)
3. **Configuration & behavior checks**:
   - `uow.max_nested_depth` and `uow.max_nested_count` are optional (defaults `8`/`128`); when explicitly set, they must be positive integers.
   - If adopting `modules/oidcserver`, confirm whether existing RPs read `tenant_id` from ID Tokens (omitted by default; opt in per client via `includeTenantID: true`).
   - `transport/http.ServerParticipant.Wrap` returns `503` Problem Details (`SERVICE_DRAINING`, `Retry-After: 1`) after quiesce.
   - Historical notes: [v0.9.1 release notes](https://github.com/pangolin-framework/pangolin/blob/v0.9.1/docs/release-notes/0.9.1.md).

---

## Upgrading from `v0.8.3` to `v0.8.5`

Update the Go module or [upgrade the bundled runtime](cli-upgrade.md) with the v0.8.5 CLI. No database migration is required. If your UI uses the [effective permission list](../security/authorization.mdx), refresh it and check that restricted actions are hidden.

## Upgrading from `v0.8.2` to `v0.8.3`

1. Back up the database. Upgrade the runner and enabled modules together. Keep out-of-order migrations enabled and apply them before starting the new services. Strict ordering rejects lower versions.
2. **MySQL 8.4** — Stop affected writers before applying the [Organization and Jobs migrations](../data/migrations.md). Versions `3100000` and `4000000` handle parent tables already using `utf8mb4_bin`. If `3100002` failed with 3780, rerun deployment. If parent and child IDs differ in case, reconcile them first. Keep the original tables and migration history.
3. **PostgreSQL** — Keep the original Tenant migration source and apply `3100005`. Follow the [Organization guide](../security/organizations.md) to provision a dedicated read-only login. New projects can set `PANGOLIN_SCOPE_AUTHORITY_DSN`. Leaving it unset preserves the existing connection.
4. **Existing CLI projects** — Check the root `go.mod` after the [runtime upgrade](cli-upgrade.md). To adopt the dedicated login, compare `foundation/profile.go`, `compose.yaml` and `deploy/init/002-organization.sql` with the new Organization template and provision the role separately on existing databases. The upgrade preserves these project files.

---

## Upgrading from `v0.8.1` to `v0.8.2`: Downstream Adoption Fixes, Row Locking & API Key Pagination

:::tip[New in v0.8.2]
`v0.8.2` resolves 5 framework adoption gaps reported by downstream production deployments on `v0.8.1` (see ADR21), adding zero new third-party dependencies in root `go.mod` and shipping a single additive composite-index migration **`4930001_apikey_list_indexes.sql`** for API key pagination.
:::

| Area | `v0.8.2` Highlights | Upgrade Notes |
|---|---|---|
| **Migration Out-of-Order Backfills & Module Completeness** (`persistence/migration`) | `New` / `NewPostgres` accept `Option` values; enables checksum-verified `WithAllowOutOfOrder(true)` by default for shared framework + product ledgers; adds read-only `CheckModulesCompatibility(ctx, modules)` plus `WithRequiredModules`, `WithTableNames`, and `WithLockKey` | Zero database migrations; pass `migration.WithAllowOutOfOrder(false)` if strict monotonic numbering is desired in single-source repos; prefer `CheckModulesCompatibility` for startup checks |
| **UOW-Aware `application.Runner` Authorization Timing** (`application`) | Adds `AuthzTiming` (defaults to `AuthzTimingInUOW`, evaluated inside the opened UOW before idempotency replay) so DB-backed authorizers can read `database.Current(txCtx)` or lock rows; configurable via `WithAuthzTiming` and `CommandSpec`/`QuerySpec.AuthzTiming` | Zero database migrations; `Authorizer` now receives the transactional `context.Context` by default; select `AuthzTimingBeforeUOW` or `AuthzTimingBeforeAndInUOW` if stateless pre-connection rejection is required |
| **Driver-Neutral Row Locks & PostgreSQL Transaction Advisory Locks** (`persistence/database`, `persistence/postgres`, `persistence/bob`) | Adds `database.RowLock`, `Dialect.RowLockClause`, `QuerySpec.Lock`, `EntitySelect[T].ForUpdate/ForShare/...` (routed via `QueryWrite`/`QueryRowWrite` requiring `ReadWrite` UOW), capability flags `RowLockWaitOptions`/`TransactionAdvisoryLock`, `postgres.AdvisoryXactLock`, and `bob.RowLockGuardMod` | Purely additive; SQLite fails closed with `ErrCapabilityRequired` on `NoWait`/`SkipLocked` |
| **API Key Pagination & Composite Indexes** (`modules/apikey`, `modules/apikey/database`) | Preserves `List` and `ListByCreator`; adds `Service.ListPage` / `ListByCreatorPage` (scope/creator/filter-bound keyset `Cursor` or bounded `Offset`) and `Store.ListPage` | Apply **`4930001_apikey_list_indexes.sql`** when using `modules/apikey/database`; **custom `apikey.Store` implementations must add `ListPage(ctx, target, PageQuery)`** |
| **Strict OIDC `subject` Validation** (`modules/identity/oidc`) | Adds `oidc.ValidateSubject` (`MaxSubjectLength = 255`) and removes silent `strings.TrimSpace` across unbind and `DBStore` paths, rejecting padded or control-character subjects with `ErrInvalid` | Zero database migrations; callers previously passing whitespace-padded subjects must pass the exact subject |

---

## Upgrading from `v0.8.0` to `v0.8.1`: Auth Boundary Fixes & CLI Scaffold Fix

:::tip[New in v0.8.1]
`v0.8.1` is a zero-new-dependency, zero-new-migration, non-breaking patch release on top of `v0.8.0`: it tightens `modules/identity` sliding idle-timeout deadlines and post-check session touching, preserves `modules/identity/oidc` `IssuerURL` trailing slashes for exact OpenID Connect Discovery 1.0 §4.3 matching, and renders the active CLI version in `pangolin new` scaffolded `README.md`.
:::

| Area | `v0.8.1` Fix Highlights | Upgrade Notes |
|---|---|---|
| **Identity Session Idle Timeout & Touch Timing** (`modules/identity`, `modules/identity/database`) | Tightens `isSessionIdleExpired` to an exclusive deadline (`now >= LastSeenAt + IdleTimeout`, matching absolute `ExpiresAt`); adds upfront/pre-touch `ctx.Err()` and ownership checks across `VerifySession`, `checkTokenAccountStatus`, and `Refresh`, invoking `Store.TouchSession` only after all checks (and refresh token issuance) pass | Zero database migrations; requests arriving at exactly `LastSeenAt + IdleTimeout` now expire. Callers running additional post-verification rejection checks should run inside a `ReadWrite` UOW that rolls back on rejection, or inside a `ReadOnly` UOW |
| **OIDC `IssuerURL` Trailing Slash Preservation** (`modules/identity/oidc`) | `normalizeAndSealProvider` trims surrounding whitespace only and stores `IssuerURL` verbatim (preserving trailing `/`); `HandleCallback` and `validateTicketAgainstProvider` match `IssuerURL` verbatim per OIDC Discovery 1.0 §4.3 (supporting Auth0, Entra ID, Keycloak, and other trailing-slash issuers) | Zero database migrations; configure trailing-slash issuers verbatim in `ProviderConfig.IssuerURL`. Existing providers without trailing slashes are unaffected |
| **CLI Scaffold README & Tri-Locale Docs** (`internal/scaffold`, `docs/site`) | Renders `{{VERSION}}` dynamically in `pangolin new` `README.md` instead of the hardcoded `0.1.0` string; syncs `v0.8` hardening guidance and sub-module install commands across all three locales | Install updated CLI via `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` |

---

## Upgrading from `v0.7.1` to `v0.8.0`: Creator-Bound API Keys, Multi-Module Concurrency Fences & RLS Hardening

:::tip[New in v0.8.0]
`v0.8.0` delivers a controlled breaking security upgrade across `modules/apikey`, `security/policy`, `security/scope`, `tenancy`, `modules/organization`, `modules/identity`, and `platform/jobs` (see ADR16): persisted `AuthorityModeIndependentService` vs. `AuthorityModeCreatorBound` modes, removal of the concrete-type-asserting `svc.Authorizer(base)` in favor of `svc.NewAuthorizer(apikey.AuthorizerConfig) (policy.Authorizer, error)`, public `policy.PrincipalAuthorizer` / `policy.RestrictionChecker` and `scope.MembershipChecker` contracts, and trusted worker `Revalidate` + `Store.GetForShare` transactional row locking. Schema ships via additive tri-engine migration **`4920001_apikey_authority_mode.sql`** (existing rows explicitly backfill to `'independent_service'`).
:::

| Area | `v0.8.0` Highlights | Upgrade Notes (Including Breaking Changes) |
|---|---|---|
| **Dual-Mode API Keys & Explicit Authorizer Composition** (`modules/apikey`, `modules/apikey/database`) | Adds `AuthorityModeIndependentService` / `AuthorityModeCreatorBound`, `NewCreatorAuthority`, `CurrentKey`, `KeyPrincipalID`, `Revalidate`, and `Store.GetForShare`; replaces `svc.Authorizer(base)` with `svc.NewAuthorizer(apikey.AuthorizerConfig{...}) (policy.Authorizer, error)` | Apply **`4920001_apikey_authority_mode.sql`**; explicitly set `apikey.Config.DefaultMode` (and `CreatorAuthority` when allowing `CreatorBound`); migrate `svc.Authorizer(base)` to `svc.NewAuthorizer(...)` and handle `error`; custom `apikey.Store` implementations must persist `AuthorityMode` and implement `GetForShare` |
| **Stable Policy Composition & Unified Ancestor Deny** (`security/policy`) | Adds `PrincipalAuthorizer`, `RestrictionChecker`, and `RulesExplicitlyDenied`; unifies `*policy.GrantAuthorizer` ancestor explicit-deny propagation across User/Role/Tenant/System layers | Transparent `Authorizer` decorators never alter allow/deny outcomes; review any legacy policies that relied on Role/Tenant ancestor denies not blocking child permissions |
| **Neutral Membership & Liveness Ports** (`security/scope`, `tenancy`, `modules/organization`, `modules/identity`) | Adds `scope.MembershipChecker` (implemented by `scope.Registry`, `tenancy.Provider`, `organization.Provider`/`Store`) and `identity.Service.CheckAccountActive` | Purely additive; no breaking changes |
| **API-Key Delegated Background Jobs** (`platform/jobs`, `platform/jobs/database`, `platform/jobs/postgres`) | Adds non-secret `jobs.Job.CredentialID`, enables `Delegated: true` for `Actor.Kind == "service" && CredentialID != ""`, and verifies `CredentialID` binding on `Enqueue` | Zero database migrations; workers call `apikey.Service.Revalidate(..., LockRow: true)` in `CheckActor` and final `uow.ReadWrite` commit transactions |
| **OIDC Pending Approval & UOW Commit Safety** (`modules/identity/oidc`) | Evolves `CompleteUnboundCreate` to return `(CreateResult, error)` (`CreateAuthenticated` / `CreatePendingApproval`) with `err == nil` on pending accounts so wrapping `uow.Within` commits `Account` + `ExternalLink` atomically, and pre-validates provider policy before burning `LinkTicket` | **Breaking signature change**: update `tokens, acc, err := oidcSvc.CompleteUnboundCreate(...)` to `res, err := oidcSvc.CompleteUnboundCreate(...)` and branch on `res.Status` |
| **Blob Hard Quota, Upload Leases & UOW Guards** (`platform/blob`, `platform/blob/database`) | Unifies `QuotaReserveStore`, `CommittedTransitionStore`, `ExpiredStagedClaimStore`, and new `StateUploading` lease fencing (`ReserveAndInsertUploading` / `RenewUploadLease` / `CompleteUpload` / `ClaimExpiredOrphan`) directly into `blob.MetadataStore`; `Stage` and `Overwrite` fail closed inside active UOWs (with new two-phase `OverwriteFromStaged` for in-UOW replacement); `Register` fails closed when `QuotaFeature` lacks `WithQuotaChecker` | Apply **`4920002_blob_quota.sql`** and **`4920003_blob_upload_lease.sql`** (includes SQLite 12-step rebuild); **breaking interface change**: custom `blob.MetadataStore` implementations must provide the unified atomic contract; ensure `Stage` executes outside `uow.Within` |
| **OIDC Trust Generation Isolation & Multi-Origin Role Ownership** (`modules/identity/oidc`, `security/policy`, `security/policy/database`) | Adds `ProviderConfig.Generation`, `ExternalLink.IssuerURL`/`ProviderGeneration`, `RotateProviderTrust`, and `ErrIssuerChangeDenied` (blocks in-place `IssuerURL`/`ClientID` changes when links exist); `CompleteUnboundCreate`/`CompleteUnboundBindForAccount` re-check `AllowedGroups` and trust generation; `policy.RoleAssignment` adds first-class `Origin` with atomic `SyncOriginRoles` / `UnassignRoleByOrigin` and stable origin lock rows so manual and multi-IdP roles never clobber one another | Apply **`4920004_oidc_issuer_generation.sql`**, **`4920005_policy_role_assignment_origin.sql`**, and **`4920006_policy_origin_lock.sql`** (reconcile legacy pre-origin role assignments explicitly); **breaking interface change**: `oidc.Store` link methods take `generation` plus `CountProviderLinks`; `policy.GrantStore` adds `UnassignRoleByOrigin` and `SyncOriginRoles` |
| **OIDC configuration revision, provider incarnation and instance-exact link fence; Blob hard lease, tombstone fence re-verification and cleanup ownership; transactional version-prune tombstones** (`modules/identity/oidc`, `platform/blob`, `platform/blob/database`, `modules/objectversioning/blob`) | `ProviderConfig` adds `Revision` (optimistic-concurrency token for the whole configuration) and `Incarnation` (an identity never reused after delete/re-create); `AuthState`/`LinkTicket` bind `ProviderIncarnation`; `ExternalLink` adds immutable `LinkID` and `RoleOrigin()`; `Config.LinkTx` runs callback, create/bind and unbind in one transaction shared by Store and RoleStore, and every login/unbind passes the `(link_id, account_id)` instance fence (`UpdateLinkSyncedRoles` / `VerifyLink` / `DeleteLink`) whether `RoleStore` is wired or `nil`. The blob upload lease becomes a hard lease, `MarkDeleting` rejects `StateUploading`, `Stage` verifies destructive ownership via `AbandonUpload` before `Provider.Delete`, and GC finalizes tombstones via `FinalizeOrphan` (re-verifying that the fence was not extended). `modules/objectversioning/blob.PruneCleanup` runs inside an active writable UOW, protects shared/restored version references, and writes durable `StateDeleting` tombstones without pre-commit physical deletes | Apply **`4920008_oidc_provider_revision.sql`** and **`4920009_oidc_link_id.sql`**; **breaking changes**: provider updates must send back the `Revision` and `Incarnation` they read (else `ErrConflict`), `oidc.Store.CompareAndSwapProvider` takes expected revision, and `oidc.Store` adds `VerifyLink(ctx, link)` while `UpdateLinkSyncedRoles` and `DeleteLink` now take `ExternalLink`; `blob.MetadataStore.CompleteUpload` takes `now`, `ClaimExpiredOrphan` takes a fence time, and `AbandonUpload` and `FinalizeOrphan` are new. OIDC logins in progress during the upgrade must be restarted. Both `BeforeOverwrite` and `PruneCleanup` in `modules/objectversioning/blob` require an active writable UOW (standalone `Container.Overwrite` returns `UOW_REQUIRED`, so `Stage` outside the UOW and call `OverwriteFromStaged` inside it; pruned physical bytes are reclaimed post-commit by `Registry.CollectOrphans`). Every `security/policy/database` read and write outside a UOW runs in a short store-owned transaction carrying the bound RLS scope on PostgreSQL and commits in one transaction on all three engines. See ADR18, ADR19 and ADR20 |
| **SerialNumber, Settings, Webhook, PubKeyAuth, APIKey & Router Hardening** (`modules/{serialnumber,webhook,pubkeyauth,apikey}`, `platform/{settings,cache/redis}`, `kernel/clock`, `transport/http`, `tools/archguard`) | `pubkeyauth.Store.ConsumeChallenge` now requires `expectedFingerprint` directly (removing the unchecked signature and optional `CheckedChallengeStore`); `webhook.Store` unifies into single-transaction `FinalizeDelivery` (enforcing `lease_until > now`, delivery update, and circuit-breaker update atomically); `settings/database.RunAtomic` marks `SetRollbackOnly` on active-UOW error or panic and closes escaped `WritableProvider` views with `ErrTxClosed`; `serialnumber.SettingsStore` embeds `settings.AtomicProvider` and adds `MigrateV050CountersStrict` (`DryRun`/`Strict` + PostgreSQL `BYPASSRLS` preflight); `VersionedRouter` fails closed on normalized OpenAPI path collisions (`RouteMeta.ExcludeFromOpenAPI` / `OpenAPIPath`); `apikey.NewWorkerRevalidateRequest` enforces `LockRow: true` (linearizing key revocation while creator liveness/roles remain an in-operation snapshot); `archguard` blocks top-level `WHERE ... OR` tautologies and unfiltered `UNION` branches | **Breaking interface changes**: custom `pubkeyauth.Store`, `webhook.Store`, and `serialnumber.SettingsStore` implementations must match the unified atomic contracts; disambiguate colliding ServeMux OpenAPI paths via `ExcludeFromOpenAPI` or `OpenAPIPath`; `v0.5.0` serialnumber upgraders should preflight with `MigrateV050CountersStrict(..., V050MigrationOptions{DryRun: true, Strict: true})` |
| **PostgreSQL App Role Startup Check, Outbox/Inbox, TenantDB, DI & ArchGuard Hardening** (`persistence/{postgres,tenantdb}`, `events/{outbox,inbox,nats}`, `kernel/di`, `tools/archguard`) | Adds `postgres.ValidateAppRole` / `(*Resource).ValidateAppRole` / `ErrUnsafeRole` / `WithOwnedSchemas` / `WithForceRLSTables` (rejects `SUPERUSER`, `BYPASSRLS`, any `MEMBER` privilege escalation, and table ownership, wired into startup checks); tightens `outbox.Policy.Validate()` to require `SendTimeout < Lease`; adds `tenantdb.RouterConfig.RequireDedicated` fail-closed mode; adds `inbox.Receiver.ReceiveWithReject` paired with `nats.Delivery.Reject(ctx)`; decouples `kernel/di` singleton construction from request scope cancellation and values; extends `archguard` to block `.Begin()`, `.Conn()`/`.Acquire()` handles, and `pgx.Connect*` while splitting rules into focused files | **Tightened validation**: existing `outbox.Policy` configurations with `SendTimeout >= Lease` now fail `Policy.Validate()` at startup—set `SendTimeout` strictly less than `Lease`; on PostgreSQL apply **`4920007_jobs_worker_enqueue.sql`** (minimal worker enqueue column grant) |

---

## Upgrading to `v0.7.1`: Unified DI Clock (`kernel/clock`), Anti-Bypass Guardrails & `retract v0.7.0`

:::tip[New in v0.7.1]
`v0.7.1` supersedes `v0.7.0` (adding `retract v0.7.0` to the root `go.mod` and all four publishable sub-module `go.mod` files to resolve the earlier `sum.golang.org` tag mismatch), introduces the unified DI-injectable **`kernel/clock`** package (`Clock` / `TimerClock` / `System()` / `*Fake`) with automatic host built-in Singleton injection, parameterizes all 23 SQL `now()` DML queries in `events/postgres` and `platform/jobs/postgres`, adds 5 anti-bypass clock rules in **`tools/archguard`**, and hard-locks two-stage release publishing. Zero new database migrations.
:::

| Area | `v0.7.1` Highlights | Upgrade Notes |
|---|---|---|
| **Unified DI Clock** (`kernel/clock`, `kernel/di`, `kernel/module`, `kernel/runtime`, `kernel/app`) | Zero-dependency `kernel/clock` (`Clock` / `TimerClock` / `System()` / `*Fake` / `NewSentinelFake()` / `clock.Func`); `kernel/runtime` automatically registers `clock.Clock` and `clock.TimerClock` as host built-in Singletons via `ProvideBuiltIn` (`app.WithClock` / `runtime.Options.Clock`), injectable into any module constructor without boilerplate `DependsOn` | Callers previously passing `func() time.Time` to `WithClock(...)` or `Config.Clock` should pass a `clock.Clock` directly or wrap with `clock.Func(fn)` |
| **Eliminated Wall-Clock & SQL `now()` Hardcoding** (`events/*`, `platform/*`, `persistence/*`, `security/*`, `modules/*`, `observability`) | All 30 existing clock options unified onto `clock.Clock` and all 17 previously hardcoded/partial components wired for clock injection; all 23 DML `now()` calls in `events/postgres` (14) and `platform/jobs/postgres` (9) parameterized via `s.clock.Now().UTC()` | Zero database migrations; tests can now verify expiry and leases deterministically with `*clock.Fake` / `clock.NewSentinelFake()` and zero `time.Sleep` |
| **Static Clock Anti-Bypass Guardrails** (`tools/archguard`, `internal/scaffold`) | Adds 5 static rules (`CLOCK_NO_DIRECT_WALL_CLOCK`, `CLOCK_NO_DIRECT_SLEEP_OR_TIMER`, `CLOCK_NO_INLINE_SYSTEM_CLOCK`, `CLOCK_NO_SQL_WALL_CLOCK`, `TEST_NO_WALL_CLOCK_WAIT`) plus dynamic nested Go sub-module discovery; `pangolin new` enables `EnforceClockDiscipline` and `EnforceTestClockDiscipline` by default | Annotate genuine OS deadline or live-broker waits with `//archguard:allow-wall-clock reason=...` or `//archguard:allow-test-wait reason=...` |
| **Go Module Retract & Two-Stage Release Pre-Push Locks** | Root and all 4 publishable sub-modules declare `retract v0.7.0`; `.githooks/pre-push` blocks deleting/moving release tags, mixing `main` with tag pushes, and pushing >3 tags alongside a root release tag | Pin directly to `@v0.7.1` instead of retracted `v0.7.0` |

---

## Upgrading from `v0.6.0` to `v0.7.0`: UOW Alignment, Enterprise Identity/OIDC/Policy/PubKey/API-Key & Offline Audit Verification

:::tip[New in v0.7.0]
`v0.7.0` fixes the OIDC `RequireApproval` missing `ExternalLink` bug, aligns six active DB stores with `persistence/uow` (eliminating SQLite `MaxOpen(1)` deadlocks and enabling atomic multi-store rollback), and evolves `identity.Store`, `policy.GrantStore`, `pubkeyauth.Store`, and `apikey.Store` cleanly before `v1.0.0`. All existing `3000001`–`4900002` migrations remain immutable; schema additions ship as additive tri-dialect migrations **`4910001`–`4910004`** (keeping application migrations at `5000000+`).
:::

| Area | `v0.7.0` Highlights | Upgrade Notes |
|---|---|---|
| **UOW-Aware DB Stores** (`identity/database`, `identity/oidc`, `pubkeyauth/database`, `apikey/database`, `keyring/database`, `settings/database`) | All six DB stores participate automatically in active `persistence/database.Current(ctx)` transactions without deadlocking SQLite `MaxOpen(1)`; `settings/database` defers cache invalidation publish until `uow.Committed` | Custom implementations of `identity.Store`, `policy.GrantStore`, `pubkeyauth.Store`, or `apikey.Store` must implement the newly added methods |
| **Account Lifecycle & Optional Email** (`modules/identity`, `modules/identity/database`) | Fixes kept-session (`KeepSessionID`) access token rejection after `ChangePassword` / `RevokeAllOtherSessions`; adds `AllowOptionalEmail` (multi empty-email coexistence), `UpdateProfile` / `AdminUpdateAccount` (preserving `Revision`), `DeleteAccount` + `OnAccountDeleted`, `ResetPassword` / `ResetPasswordSystem`, `RegisterRequest.InitialState`, `CreateExternalAccountWithOptions`, dynamic `TTLResolver`, `IdleTimeout`, `SessionTouchInterval`, and custom `Permissions` | Apply **`4910001_identity_optional_email.sql`** (SQLite performs a safe FK-preserving 12-step rebuild) |
| **Enterprise OIDC & Linking** (`modules/identity/oidc`) | Persists `ExternalLink` before returning `ErrAccountPending` in `CompleteUnboundCreate`; adds `AllowPrivateNetworks` / `AllowLoopback`, per-provider `CAPEM` / `InsecureSkipVerify` / `HTTPClientForProvider`, `AllowedGroups`, `RegistrationMode`, pluggable `StateStore`, `PeekLinkTicket`, `CompleteUnboundBindForAccount`, `ListAccountLinks`, and `UnbindAccountLink` | Apply **`4910002_oidc_enterprise.sql`** |
| **Policy Role Lookups & Cascade Delete** (`security/policy`, `security/policy/database`) | Adds `GetRoleByName`, `RoleHolderCounts`, `RoleHolders`, `ListRoleAssignments`, `DeleteRoleCascade`, and `WithPermissionCodes` | Zero database migrations |
| **PubKeyAuth, API Keys & Offline Audit** (`modules/pubkeyauth`, `modules/apikey`, `platform/audit`) | `pubkeyauth`: `RevokeKeyWithReason`, `ListKeysForOwner`, `GetEnrollmentForViewer`, `AllowPaddedBase64`, `AllowEmptyDeviceLabel`, `PermissionManage`; `apikey`: Base62 prefix/length settings integration, `RevokeWithReason`, `ListByCreator`, `AllowEmptyName`, `Permissions`; `audit`: `PreviewArchiveBefore`, `ChainReport.ArchivedThroughSeq`/`ArchivedArchiveID`, and `VerifyArchiveChain` | Apply **`4910003_pubkeyauth_revoke_meta.sql`** and **`4910004_apikey_revoke_reason.sql`** when adopting those modules; `audit` requires no migration |

---

## Upgrading from `v0.5.1` to `v0.6.0`: `modules/pubkeyauth` & Four-Layer Audit Extensions

:::tip[New in v0.6.0]
`v0.6.0` introduces **`modules/pubkeyauth`** (Public-Key Challenge-Response Authentication with Out-of-Band Enrollment following RFC 10027 Section 6.1.16), formally deprecates legacy **`modules/deviceauth`**, and extends **`platform/audit`** and **`platform/audit/http`** with four orthogonal extension layers. All existing `3000001`–`4800035` migrations remain strictly immutable; new schemas ship as additive migrations **`4900001_pubkeyauth.sql`** and **`4900002_audit_v060.sql`**.
:::

| Area | `v0.6.0` Highlights | Upgrade Notes |
|---|---|---|
| **Public-Key Challenge-Response Auth with Out-of-Band Enrollment** (`modules/pubkeyauth`, `modules/pubkeyauth/database`, `security/identity`) | New standalone auth module implementing out-of-band Ed25519 enrollment with NO code at registration, approval-time confirmation code generation (`awaiting_confirmation` → `ConfirmEnrollment` with typed `*InvalidCodeError{AttemptsLeft}`), manual key import (`ImportKey`), configurable `Protocol` (Audience / Domain Tags / 3 headers / encodings), verify-before-consume single-use 32-byte challenges, audience-bound dual-proof rotation, and `security/identity.PublicKeyKind` | Apply **`4900001_pubkeyauth.sql`** when adopting `modules/pubkeyauth` |
| **Legacy Device Auth Deprecation** (`modules/deviceauth`, `modules/deviceauth/database`) | Marked `// Deprecated:` in Go docstrings and documentation; retained compiling with tests for `v0.5.1` compatibility with no further feature work | Migrate new and existing deployments to [`modules/pubkeyauth`](../security/auth-modules/pubkey-auth.md) |
| **Four-Layer Audit Extensions** (`platform/audit`, `platform/audit/http`) | `Record.Extra` built on `domain.ExtraProperties` + `ExtensionManager`, fail-closed sensitive-key guard + `WithExtraRedactor`, `WithEnricher`, same-tx `WithWriteHook`, cross-3-DB B-Tree index table `record_attributes` (`WithIndexedProperties`), multi-action `Actions[]` / `Attributes` / `seq` keyset `Cursor` / `Order`, `ExportWithCursor`, `WithCSVExtraColumns`, `pangolin-audit-v3` (bit-identical `v2` when `Extra` is empty), `WithEntryHasher` / `WithGenesisHash` / `WithLegacyVerifyHashers`, and `platform/audit/http` header/query/projector options | Apply **`4900002_audit_v060.sql`** via `audit.ChainMigrationsFor(engine)`; base `audit.Migrations` stays frozen at `3000002` |

---

## Upgrading from `v0.5.0` to `v0.5.1`: Security & Correctness Patch and Additive Migrations

:::tip[New in v0.5.1]
`v0.5.1` is a comprehensive full-repository security, correctness, and 7-dimension quality-gate hardening release covering **both `v0.5.0` and pre-`v0.5.0` (`v0.1.0`–`v0.4.0`) modules**. All previously released `3000001`–`4800008` migrations remain strictly immutable; schema updates are delivered via backward-compatible additive patch migrations **`4800009`–`4800035`**.
:::

| Area | `v0.5.1` Hardening Highlights | Upgrade Notes |
|---|---|---|
| **Serial Numbers & 3-DB Sequences** (`modules/serialnumber`, `platform/sequence`) | Added static injectivity prover for variable-width custom disks (`AMBIGUOUS_DISK_SYMBOLS`), DP `Start` parsing, length-prefixed `CounterKey`, 96-bit `StructureHash`, 3-DB `int64` overflow guards, deadlock-free MySQL single-statement UPSERT, `PermissionManageGlobal`, and bounded pagination | Apply **`4800009_sequence_v051.sql`** (PG Host RLS + MySQL `utf8mb4_bin`); ambiguous custom disks are now rejected at compile time |
| **Object Versioning, Tags, Blob & State Machine** (`modules/objectversioning`, `modules/objecttags`, `platform/blob`, `platform/statemachine`) | Full `(tenant_id, scope_kind, scope_id)` owner isolation and native atomic `UpsertLabel` on versioning tables; `CheckVisible` enforced on `objecttags` reads/writes; `blob` path traversal guard & post-commit deletion; `statemachine` tenant checks in `CanFire`/`PermittedTriggers` and fail-closed authorizer errors | Apply **`4800010_objectversioning_v051.sql`** and **`4800033_blob_v051.sql`** |
| **Workflow & Process Manager** (`modules/workflow`, `modules/processmanager`) | Hardened `Suspend`/`Resume` gates, transactional state isolation, concurrent event delivery, and compensation error tracking; fixed `processmanager` `ScheduleTimeout` persistence against `jobs/database.Store`, post-commit detached timeout cancellation, and full owner scope isolation | Apply **`4800011_workflow_v051.sql`** and **`4800012_processmanager_v051.sql`** |
| **Propagation, UOW Routing, Definitions, TenantDB & ExtProps** (`transport/http/propagation`, `persistence/uow`, `persistence/tenantdb`, `platform/definitions`, `domain`) | `propagation.Middleware` is now fail-closed by default (returns 401 on missing header; set `AllowMissingHeader: true` explicitly for mixed public/propagated routes); fixed nested `Required` under `NewRoutingManager` and `leasedTx.Commit` deadlock/hook forwarding; `Impersonate` auto-clears active UOW/Scope/Tenancy; native atomic UPSERT in `definitions`; hardened `ExtraProperties` `int64`/`NaN`/`Inf` bounds and `archguard` checks | Apply **`4800013_definitions_v051.sql`** and **`4800014_tenantdb_v051.sql`**; explicitly set `AllowMissingHeader: true` if unauthenticated routes pass through `propagation.Middleware` |
| **Core Persistence, Security, Organization & Auth Modules** (`persistence/*`, `security/*`, `tenancy`, `modules/{organization,identity,apikey,deviceauth}`) | Fixed `persistence/bob` SQL `OR`-precedence isolation, enforced `mysql.Open` `ClientFoundRows`/`ParseTime`/`UTC` and `sqlite` `_foreign_keys=1`, hardened `policy` Deny precedence + PG `FORCE RLS`, added MySQL/SQLite persistent `ownerless` triggers + `Resume()` owner check in `organization`, atomic TOTP anti-replay & session revision checks in `identity`, OIDC `email_verified`/SSRF guards, `apikey` rotate ceiling + CAS, and `deviceauth` `confirm_code_hash` redaction + brute-force lockout | Apply **`4800015`–`4800018`**, **`4800024`–`4800025`**, and **`4800027`–`4800030`**; on MySQL 8.4 with `log_bin=ON`, applying trigger migration `4800017` requires `SUPER` or `log_bin_trust_function_creators = 1` |
| **Events, Jobs/Cron, Audit, SaaS & CLI** (`events/*`, `modules/realtime`, `platform/{audit,jobs,settings,i18n,features}`, `modules/{webhook,sharelink}`, `internal/scaffold`) | Upgraded `audit` to `pangolin-audit-v2` length-prefixed hashes, PG `FORCE RLS`, deadlock-free MySQL X-lock, and CSV injection neutralization; enqueue-first Cron & lock-ordered `jobs.Purge`; `inbox.Candidates()` avoiding head-of-line blocking; `webhook` cross-scope isolation & SSRF validation; `sharelink` UOW participation; `i18n` rejecting host `Local` TZ; `scaffold` backup symlink rejection | Apply **`4800019`–`4800023`**, **`4800026`**, **`4800031`–`4800032`**, and **`4800034`–`4800035`** |

### Additive Patch Migrations in `v0.5.1` (original `3000001`–`4800008` unchanged)

- **`v0.5.0` module patches (`4800009`–`4800014`)**: `4800009_sequence_v051.sql`, `4800010_objectversioning_v051.sql`, `4800011_workflow_v051.sql`, `4800012_processmanager_v051.sql`, `4800013_definitions_v051.sql`, `4800014_tenantdb_v051.sql`
- **Tenancy, Scope, Organization & Idempotency (`4800015`–`4800018`)**: `4800015_tenancy_v051.sql` (MySQL), `4800016_scope_catalog_v051.sql` (MySQL), `4800017_organization_v051.sql` (MySQL/SQLite), `4800018_idempotency_v051.sql` (MySQL)
- **Events, Jobs/Cron & Audit Chain (`4800019`–`4800023`)**: `4800019_events_v051.sql`, `4800020_jobs_v051.sql`, `4800021_jobs_cron_v051.sql`, `4800022_audit_v051.sql` (MySQL), `4800023_audit_chain_v051.sql`
- **KeyRing, Permissions, Settings & Auth (`4800024`–`4800030`)**: `4800024_keyring_v051.sql`, `4800025_permissions_v051.sql`, `4800026_settings_v051.sql`, `4800027_identity_v051.sql`, `4800028_identity_oidc_v051.sql`, `4800029_apikey_v051.sql`, `4800030_deviceauth_v051.sql`
- **i18n, Editions, Blob, Webhook & ShareLink (`4800031`–`4800035`)**: `4800031_i18n_v051.sql`, `4800032_editions_v051.sql`, `4800033_blob_v051.sql`, `4800034_webhook_v051.sql`, `4800035_sharelink_v051.sql`

---

## Upgrading from `v0.2.0` to `v0.3.0`: Defect Fixes & New Migrations

:::tip[New in v0.3.0]
Alongside the new authentication and API governance modules, `v0.3.0` remediates **18 core audit defects (`PGL-001`–`PGL-018`)** found in `v0.2.0`, covering concurrent queue backpressure, UOW resource cleanup, version overflow, DataFilter type safety, SQLite concurrency, and `archguard` bypass hardening.
:::

| Area | `v0.2.0` Defect Fixed / Hardened Behavior | Upgrade Notes |
|---|---|---|
| **Outbox / Inbox / Jobs Concurrent Capacity** (`events/database`, `platform/jobs/database`) | Fixed a race where concurrent writes checking capacity via `COUNT(*)` could overshoot limits; replaced with atomic $O(1)$ `queue_counters` row locking with synchronized reclamation on `Purge`/completion across PostgreSQL, MySQL, and SQLite | Apply **`3200003_events_capacity.sql`** and **`4000002_jobs_capacity.sql`** |
| **UOW `Begin` Cleanup & Typed-Nil Guard** (`persistence/uow`) | Fixed potential connection leaks and panics when a custom `Resource.Begin` returns an error alongside an opened `Transaction` or a Go typed-nil interface; abandoned transactions now automatically `Rollback`/`Release` within `CleanupTimeout` | Non-breaking, active automatically |
| **Optimistic Lock Overflow Guard** (`domain`, `persistence/database`) | Added `domain.ErrVersionOverflow` and `domain.ValidateNextVersion` to prevent silent `int64` wraparound when incrementing `math.MaxInt64` | `NextVersion` returns `ErrVersionOverflow` at `MaxInt64` |
| **DataFilter Strict Typing & Explicit Protection** (`persistence/datafilter`) | Replaced fragile type-name heuristics with explicit `datafilter.RegisterProtected[F]()`, recursive embedded-type inspection, and security capability contracts protecting `scope`/`tenancy`/`database.Owner`; rejects multi-level pointers (`**T`) and unnamed types without false-positively blocking business types containing `tenant` | Register custom security boundary types via `datafilter.RegisterProtected[T]()` |
| **SQLite Default Pool Pragmas** (`persistence/sqlite`) | File-backed SQLite now appends `_pragma=busy_timeout(5000)` and `_pragma=journal_mode(WAL)` by default (while still enforcing `foreign_keys(1)`), eliminating immediate `SQLITE_BUSY` failures under concurrent readers/writers | Callers may override `busy_timeout`/`journal_mode` in DSN; `foreign_keys(1)` stays enforced |
| **`tools/archguard` Semantic Hardening & Permission Check** | Added aliased-import & function-value tracking, SQL comment stripping, strict `WHERE`/`ON` soft-delete predicate verification (closing `SELECT deleted_at` / comment bypasses), mandatory non-empty `reason=...` on escape directives, and `DefinedPermissions` (`PERMISSION_UNDEFINED`) | Ensure existing escape comments include a non-empty `reason=...` |
| **`kernel/vfs` Typed-Nil Guard & Race Fixes** | `MountLayer` rejects typed-nil `fs.FS` values before runtime panic; fixed concurrent test races in `kernel/module` and `security/keyring`, and added 8 core benchmarks | Non-breaking |

### New Framework Migration Versions in `v0.3.0`

- **Core capacity fixes (required when upgrading existing deployments)**: `3200003_events_capacity.sql` (`events/database`), `4000002_jobs_capacity.sql` (`platform/jobs/database`)
- **Optional `v0.3.0` modules**: `4200001_keyring.sql`, `4300001_permissions.sql`, `4300002_settings.sql`, `4400001_identity.sql`, `4400002_identity_oidc.sql`, `4500001_apikey.sql`, `4600001_deviceauth.sql` (application migrations remain at `5000000+`)

---

## 1. How to Pin Dependencies Deterministically

- **Standard Go projects**: Pin an exact release tag in `go.mod` via `go get github.com/pangolin-framework/pangolin@v0.11.1`, and commit both `go.mod` and `go.sum` to version control so local builds and CI resolve identical dependency versions.
- **CLI-generated projects**: Keep your installed `pangolin` CLI (`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1`), bundled `framework/`, and `runtime-manifest.json` aligned on the same version; always perform upgrades using the target version's `pangolin upgrade` with three-way diffing and checksum verification.

---

## 2. Four Standard Checks Before Upgrading Any App

1. Review target version documentation and API/required-config changes (remember that **event `SchemaVersion` is independent of the framework version**—never mutate existing published event formats in place during a framework upgrade).
2. Update dependencies in an isolated test environment first and run the full test suite.
3. Verify database schema compatibility; if schema changes are included, always take and verify a backup per [Backup, Restore, and Upgrade Checks](../platform/backup-restore.md).
4. Confirm your rollback plan, run deployment migrations first, and then roll out API and Worker binaries.

---

## 3. Safe Upgrade Workflow for CLI-Generated Projects (`pangolin upgrade`)

For projects created with `pangolin new`, the framework provides a four-step workflow designed around **preview first, zero silent overwrites, automatic backups, and verifiable rollback** (run with the target version's matching CLI from the generated project root; for complete flags, expected output, and rollback commands, see [Safe Upgrade CLI Reference](cli-upgrade.md)):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Step 1: Read-only preview of version differences and per-file classifications (zero writes)
pangolin upgrade plan

# Step 2: Read-only dry run for conflicts or missing files; exits non-zero on conflict (zero writes)
pangolin upgrade --dry-run

# Step 3: Safely apply new framework/ and manifest when conflict-free (auto-backups to .pangolin-backup/<UTC>/)
pangolin upgrade runtime

# Step 4: Read-only check of version, all checksums, and build / test / vet with -mod=readonly
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Step 1: Read-only preview of version differences and per-file classifications (zero writes)
pangolin upgrade plan

# Step 2: Read-only dry run for conflicts or missing files; exits non-zero on conflict (zero writes)
pangolin upgrade --dry-run

# Step 3: Safely apply new framework/ and manifest when conflict-free (auto-backups to .pangolin-backup/<UTC>/)
pangolin upgrade runtime

# Step 4: Read-only check of version, all checksums, and build / test / vet with -mod=readonly
pangolin upgrade verify
```

</TabItem>
</Tabs>

### Understanding the 7 Three-Way Diff Classifications in `plan`

| Classification | State (Base / Local / Target) | `upgrade runtime` Behavior |
|---|---|---|
| `unchanged` | All three match identically | Untouched |
| `update` | Unmodified locally; updated in target release | Safely updated to target version |
| `keep` | Local file already matches target version | Local file preserved |
| `add` | New managed file added in target release | Added automatically |
| `remove` | Existed in base, unmodified locally, removed in target | Safely removed |
| `conflict` | Both local and target changed the file, or a changed managed file was deleted locally | **Refuses to apply**; prints only path and SHA-256 (never leaks file contents), never silently overwrites |
| `missing` | Unchanged between base and target, but deleted locally | **Refuses to apply**; prompts to restore or resolve |

- If `runtime` introduces new SQL migrations, run `go run ./cmd/migrate` after verification passes and before starting the API.
- If a failure occurs mid-apply, the CLI automatically attempts to restore from `.pangolin-backup/<UTC>/` and prints explicit rollback instructions (see [Safe Upgrade CLI Reference](cli-upgrade.md#2-automatic-recovery-and-manual-rollback) for Windows PowerShell and Bash manual restore steps).
- **Items still requiring human review**: The API/migration/settings change counts in `plan` are classification summaries only—DB migrations, event schema compatibility, profile switches, and third-party compatibility still require engineer review.

### Do Not Switch Organization Profile via Config Edits
`tenant-only` and `organization` have distinct dependency graphs and database schemas and cannot be switched by editing `pangolin.json`. Enabling organizations on an existing project requires [forward migration and inventory checks](../data/migrations.md); API startup refuses to become ready if the database profile does not match.
