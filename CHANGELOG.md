# Changelog

All notable changes to **panGOlin Framework** will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased] - 0.12.0-dev

### Fixed

- Apply external credential migrations through `4980003` before upgrading all replicas together. Restart outstanding PKCE flows. Custom stores supporting PKCE must implement `OAuthFlowStore`. Account revocation and connection changes invalidate earlier callbacks, including exchanges already in progress.
- Check the local catalog before using cached authority. Active units of work require a verified snapshot even when the deprecated `ForbidFetchInWriteTx` is false. Keep static precedence for unrelated scope kinds and enforce the bound tenant on template stores.
- Reject malformed and duplicate paging parameters, round-trip long file cursors and handle large offsets safely. OpenAPI now reflects nil byte slices and quoted JSON scalars.

- Enforce system and tenant denials in dynamic grants and require restriction checks for custom authorization. External providers abstain on unrelated kinds. Only live fetches populate the admission memo.
- Keep PKCE verifiers server-side and consume each nonce once. Share `Config.StateStore` and `StateSigningKey` across replicas. Restart pending flows on upgrade. Reject token exchanges in UOWs, cross-tenant credential access, and SQL fallback from closed units.
- Reject ambiguous keys within one case-insensitive source and malformed queries. Validate schemas before publishing routes, reject recursive containers and describe byte slices as base64 strings.
- Register external scope providers, parent edges and kind-specific permissions in both generated foundation profiles.

### Added

- **Decisions, Rules, WebAuthn/Passkeys, SCIM 2.0 & Conditional Workflows** (additive migrations `4970001_decisions.sql` through `4970006_identity_session_webauthn.sql`, PostgreSQL / MySQL / SQLite):
  - `modules/decisions`, `modules/decisions/cel`, `modules/decisions/stateful`, `modules/decisions/ai`.
  - `modules/identity/webauthn` and `security/identity.MethodWebAuthn`.
  - `modules/scim` (`modules/scim/database`, `modules/scim/http`).
  - `modules/workflow/cel` with separate `ConditionalDefinitionSpec`, `ConditionalStepSpec`, and `ConditionalDefinitionStore` contracts preserving `workflow.StepSpec` comparability and literal shape.
  - `identity.SessionAuthenticationStore` and `4970006_identity_session_webauthn.sql` preserving `identity.Session` literal shape and comparability.
  - Optional store extensions `AuthSnapshotValidator`, `KeySnapshotValidator`, `CreatorRevoker`; `persistence/database.WhereBuilder` combinators (`And`, `Or`, `Not`, `MatchLiteral`, `AlwaysTrue`, `AlwaysFalse`); `persistence/uow.OnRootDisposed` and `WriteAfterRootDisposed`; `oidcserver.Server.RevokeSubjectGrants` and `identityadapter.Adapter.IsSessionNotFound`.

### Changed

- **Authentication Cache Validation & Self-Healing (`modules/internal/authcache`, `modules/identity`, `modules/apikey`)**:
  - Positive cache hits execute one lightweight live check (`ValidateAuthSnapshot` / `KeySnapshotCurrent`, `SELECT 1`) so cross-instance revocations and secret rotations take effect immediately even when a writer loses cache connectivity.
  - `NewService` logs a warning when caching is enabled with a custom `Store` wrapper that does not implement `AuthSnapshotValidator` / `KeySnapshotValidator` (failing closed to direct store reads).
  - `authcache.Guard` queues missed epoch keys (up to 4096) when both delete and fallback epoch replacement fail, temporarily bypassing cache reads, and automatically flushes and resumes via `BypassOrRecover` once the cache recovers (bypassing permanently only if the cap is exceeded).
- **Zero/Null `kernel/cache.Key` JSON Compatibility**: `Key.MarshalJSON` emits `null` for the zero `Key{}` and `UnmarshalJSON` treats top-level `null` as a no-op while keeping ambiguous/duplicate `Host` object fields strictly rejected.
- **`oidcserver.RevokeSubjectGrants` Subject Indexing**: Maintains encrypted active-subject index entries (`sub_grant`, `sub_consent`, `sub_session`, `index_state`) in the existing Store for `O(K)` steady-state revocation without new SQL migrations (new tenants enable on first client/DCR creation; legacy tenants backfill boundedly during `RevokeSubjectGrants`; `Cleanup` remains read-only on fresh pages and purges orphaned index rows).

### Fixed

- **`identity.Service.ActivateAccountSystem` Approval Guard**: Restricts reactivation strictly to `StateSuspended -> StateActive` (idempotent on `StateActive`), rejecting `StatePending` and `StateRejected` with `ErrInvalid`. SCIM `CreateUser` explicitly passes `InitialState: identity.StateActive` so directory provisioning continues to work when self-service `RequireApproval` is enabled.
- **Consistent Post-Commit Revocation Hooks (`modules/identity`, `modules/apikey`)**: All `OnSessionRevoked` sites (including `Refresh` replay, `ChangePassword`, `ResetPasswordSystem`, `SuspendAccount`, `DeleteAccount`) and `apikey.Service.RevokeWithReason` now defer via `uow.AfterCommit`.
- **`apikey/database.Store.RevokeCreatorBoundByUser` Atomicity**: Uses a write-locked re-read loop (`FOR UPDATE` on PostgreSQL/MySQL; writer transaction serialization on SQLite; local `BeginTx` outside a UOW) with conditional `secret_hash` updates so every revoked key is returned for cache invalidation and hooks under concurrent creation or rotation.
- **`persistence/database.WhereBuilder.Not` Fail-Closed**: Appends `1 = 0` for `nil` or empty groups instead of silently omitting the negated predicate.

## [0.11.1] - 2026-12-28

Hotfix release on `main` (`v0.11.0` -> `v0.11.1`) fixing two defects reported in `v0.11.0` (`60af16b7`): concurrent `AuthorityDB` pool exhaustion / torn snapshot reads during `security/scope/hierarchy` resolution outside an active UOW, and `kernel/cache` rejecting the single-tenant default tenant ID `"host"` (`tenancy.DefaultHostTenantID`). Zero database migration changes and zero new third-party dependencies.
See [docs/release-notes/0.11.1.md](docs/release-notes/0.11.1.md) and [docs/evidence/v0.11.1.md](docs/evidence/v0.11.1.md).

### Fixed

- **Single-Connection Authority Snapshot Reuse (`internal/readsnapshot`, `security/scope/hierarchy`, `modules/organization`, `tenancy/database`)**:
  - Added internal ambient slot `internal/readsnapshot` to propagate an active read-only `*sql.Tx` keyed by `(*sql.DB, tenantID)` through `context.Context` (with deactivation on exit and automatic clearing via `uow.AttachSlot` / `uow.Detach` / `identity.Impersonate`).
  - Updated `hierarchy.Provider.withQueryer` (and all callers in `buildSnapshot`, `Parents`, and `confirmAncestors`), `organization.Store.Parents`, and `tenancy/database.Authority.Check` to reuse the active read-only snapshot for the same `(*sql.DB, tenantID)` instead of opening a second pool connection. Eliminates pool deadlocks under concurrent resolution (`MaxOpen = N`) and single-connection SQLite (`MaxOpen = 1`), and ensures ancestor and tenant membership checks observe one consistent repeatable-read snapshot.
- **Single-Tenant `"host"` Partition Support (`kernel/cache`, `tests/contract/api.json`)**:
  - Added an unexported `host bool` flag to `kernel/cache.Key`, removed the `partition == "host"` rejection from `NewKey`, and switched `Encode` to check `k.host` instead of `k.Partition == "host"`.
  - Allows default `tenancy.NewSingleTenant` deployments (`tenancy.DefaultHostTenantID = "host"`) to use `platform/cache.Scoped`, `platform/settings`, `tenancy.CachedAuthority`, and all tenant-partitioned caches cleanly (preventing `settings.Update` / `UpdateLayer` from returning `CACHE_INVALID` after persisting writes), while keeping tenant keys (`:t:host:`) and `HostKey` (`:h:`) completely disjoint in struct equality, wire encoding, `Memory`, and request memoization.

## [0.11.0] - 2026-12-27

Delivers developer-defined and parallel scope hierarchies (`security/scope/hierarchy`, `persistence/scopecatalog`, CLI `--preset scope`), field-level PII encryption/blind indexes and diff auditing (`security/pii`, `platform/audit/diff.go`), object collaboration (`modules/objectmetadata`, `modules/objectlocking`, `modules/sharelink` v2), stdlib SMTP mail and multi-channel notifications (`platform/mail`, `modules/notification`), virtual file management and streaming tabular I/O (`modules/filemanagement`, `platform/tabular`, isolated sub-module `platform/tabular/excel` using `excelize/v2`), dynamic workflow graphs and human approval governance (`modules/workflow`, `modules/approval`), Host tenant lifecycle and Events/Jobs HTTP control planes (`modules/tenantmanagement`, `events/http`, `platform/jobs/http`), and unified distributed caching with 12 hot-path caches (`kernel/cache`, `persistence/uow` tx-aware cache helpers, `platform/cache.NewScoped`, `platform/cache/redis.Module`, ADR27) plus `platform/settings.ResolveTenant`. Includes additive migrations `4959999` (PG/MySQL) and `4960001`–`4960018`, with zero new third-party dependencies in root `go.mod` and zero historical `.sql` migration edits.
See [docs/release-notes/0.11.0.md](docs/release-notes/0.11.0.md) and [docs/evidence/v0.11.0.md](docs/evidence/v0.11.0.md).

### Added

- **Declarative & Parallel Scope Hierarchies (`persistence/scopecatalog`, `security/scope/hierarchy`, `modules/aiworkspace`, `cmd/pangolin`)**:
  - Added open `resource_scopes` catalog helper (`4960001_scope_authority_open_catalog.sql`, PostgreSQL), `aiworkspace` ancestry RLS (`4960002_aiworkspace_ancestry_rls.sql`, PostgreSQL), and declarative multi-parent/parallel scope hierarchy module (`4960003_declarative_scopes.sql`, 3 engines), coexisting with `modules/organization` and zero `ALTER TABLE` on existing `ScopeAware` tables.
  - Added `pangolin module add <name> --preset scope --depends persistence,authorization`.
- **Field-Level PII Protection & Structured Audit Diffs (`security/pii`, `platform/audit`)**:
  - Added `security/pii` with versioned AES-256-GCM encryption bound to `(tenant, table, column)` AAD, deterministic HMAC-SHA256 blind indexes, masking, and mandatory UOW-audited `Unmask`.
  - Added `platform/audit/diff.go` (`NewDiff` / `DiffBuilder`) rejecting unmasked sensitive keys.
- **Object Collaboration (`domain/lockable.go`, `modules/objectmetadata`, `modules/objectlocking`, `modules/sharelink`)**:
  - Added `modules/objectmetadata` (`4960004_objectmetadata.sql`, FK-free namespace registry, `ExistsSubquery`, batch lookup, usage, orphan purge).
  - Added `modules/objectlocking` (`4960005_objectlocking.sql`, WebDAV-style hashed `lkt_` tokens, ambient propagation cleared by `uow.Detach`, audited `ForceBreak`, plus `modules/objectversioning/objectlocking` bridge).
  - Upgraded `modules/sharelink` v2 (`4960006_sharelink_v2.sql`, short-code hash lookups, `SuspendMiddleware()`, `modules/sharelink/organization` bridge, and verified downstream share claim propagation in `transport/http/propagation`).
- **Stdlib Mail & Multi-Channel Notifications (`platform/mail`, `modules/notification`)**:
  - Added pure-stdlib `platform/mail` (SMTP/STARTTLS/TLS, CRLF injection guard, localized `vfs` auto-escaped multipart templates) and `modules/notification` (`4960007_notification.sql`, inbox, opt-out preferences, mandatory security categories, and `modules/notification/realtime` bridge).
- **Virtual File Management & Streaming Tabular I/O (`modules/filemanagement`, `platform/tabular`, `platform/tabular/excel`)**:
  - Added `modules/filemanagement` (`4960008_filemanagement.sql`, `4960015_filemanagement_scoped_parent.sql`, `4959999_filemanagement_recover_parents.sql` PG/MySQL, `4960017_filemanagement_recover_parents.sql` SQLite) with short-UOW quota reservations (`403 QUOTA_EXCEEDED`), non-tx streaming I/O (`ErrTxForbidden`), magic-header MIME validation, `ActiveNameKey`, `VisibilityFilter`, trash/restore batching, and `RunCleanup`.
  - Added zero-dep `platform/tabular` streaming CSV with formula/DDE injection guard and isolated publishable Go sub-module `platform/tabular/excel` (`excelize/v2`).
- **Dynamic Workflow Graphs & Approval Governance (`modules/workflow`, `modules/approval`)**:
  - Added dynamic JSON workflow graph compilation (`4960009_workflow_dynamic.sql`, rejecting unregistered activities and sync cycles, pinning `definition_version`) and `modules/approval` (`4960010_approval.sql`, `4960014_approval_stage_round.sql`, `4960018_approval_pending_rounds.sql`) with Maker != Checker penetrating delegation chains, quorum/stage rounds, snapshot SHA-256 verification, `Reassign`, and `ReturnToStage`.
- **Host Tenant Lifecycle & Ops HTTP Control Planes (`modules/tenantmanagement`, `events/http`, `platform/jobs/http`)**:
  - Added `modules/tenantmanagement` (`4960011_tenantmanagement.sql` + `Host-only` `http` with encrypted DSNs), `events/database/admin.go` + `events/http` (zero `modules/*` imports, DLQ stats/replay with trace validation), and `platform/jobs/database/admin.go` + `platform/jobs/http` (`4960012_jobs_cron_control.sql`, `4960013_jobs_cron_owner_controls.sql`, `4960016_jobs_cron_backfill.sql`).
- **Unified Distributed Cache & Hot-Path Caching (`kernel/cache`, `persistence/uow`, `platform/cache`, `platform/cache/redis`, `platform/settings`, ADR27)**:
  - Added zero-internal-dep `kernel/cache` (`Store`, `SetNXStore`/`LoadEpoch`, `Typed[T]`, O(log N) min-heap eviction, request-scoped memo installed at HTTP/jobs/inbox entrypoints and cleared on `uow.Detach`/`Impersonate`), host DI injection (`app.WithCache`, `app.WithCacheOptions`, `cache.require_distributed`), `persistence/uow` tx-aware helpers (`InWriteTransaction`, `AfterCommit`, `CacheReadThrough`, `CacheReadStamped`, `CacheInvalidateAfterCommit`), `platform/cache.NewScoped` (SHA-256 `AuthorityRevision` and `pver` O(1) invalidation), and `platform/cache/redis` `NewKernelCache`/`Module`.
  - Wired 12 hot paths (`keyring`, `identity`, `apikey`, `tenancy`, `organization`, `scope/hierarchy`, `policy`, `settings`, `features`, `i18n`, `tenantmanagement`, `tenantdb`) and added `platform/settings.ResolveTenant` for runtime tenant policies on `identity` and `apikey`.

### Fixed

- Hardened `filemanagement` parent recovery uniqueness across PostgreSQL, MySQL (`COLLATE utf8mb4_bin` fix avoiding `Illegal mix of collations` on `utf8mb4_unicode_ci` DBs, canonical length-prefixed SHA-256 `active_name_key`), and SQLite (`uq_fm_active_root_name` partial unique index), with a real 3-DB dirty-upgrade integration test (`tests/portability/filemanagement_upgrade_test.go`).
- Removed the dev-only cron checksum bypass in `persistence/migration/checksum.go` so tampered/backfilled cron migrations fail closed with `migration.ErrIncompatible`.
- Fixed `objectmetadata` index sizing for MySQL InnoDB limits, scoped PostgreSQL `objectlocking` reads while preserving MySQL takeover reasons, enforced concurrent revocation checks, and tidied `modules/ai/openai` `go.mod`/`go.sum` for transitive `keyring`/`uow` dependencies.
- Removed erroneous `modules/objectcomments` references from tri-locale docs and updated `platform/cache.md`, `intro.md`, `compatibility.md`, `upgrading.md`, and `capability-catalog.md` for `v0.11.0`.

## [0.10.0] - 2026-12-25

Delivers the AI anti-bypass and permission-based authorization iron cage (`tools/archguard` + `pangolin check` + `pangolin module add --preset crud` + `modules/books/`), custom/parallel scope hierarchy core SPI and cross-module de-hardcoding, optional PostgreSQL RLS dual-mode (`enforced | app_only`) with bidirectional `pangolin migrate reconcile-rls`, public integration testing harness (`pangolintest`), optional DI UUID contract (`kernel/uid`), HTTP CORS/CSRF/multi-mode API versioning (`Path`/`Query`/`Header`)/SSE/streaming endpoints, resilient outbound HTTP client (`platform/httpclient`) with RFC 8693 token exchange (`transport/http/propagation/tokenexchange`), and the tri-locale Capability & Package Catalog pinned in `llms.txt`. Includes all `v0.9.2` `modules/pubkeyauth` live owner liveness fixes. Zero new third-party dependencies in root `go.mod`, zero historical `.sql` edits, and zero new database migrations.
See [docs/release-notes/0.10.0.md](docs/release-notes/0.10.0.md) and [docs/evidence/v0.10.0.md](docs/evidence/v0.10.0.md).

### Added

- **Optional DI UUID & Postgres RLS Dual-Mode (`kernel/uid`, `persistence/database`, `persistence/postgres`, `persistence/migration`, `cmd/pangolin`)**:
  - Added zero-external-dependency `kernel/uid` (`UUID`, `Generator`, monotonic RFC 9562 `NewV7(clk)`, `NewV4()`, `NewFake(...)`, host default Singleton via `kernel/runtime` / `kernel/app` `WithUID`).
  - Added `database.RLSMode` (`enforced` default | `app_only`), `WithPostgresRLS(false)` Goose statement filter (preserving raw SQL SHA-256 checksums + recording `rls_posture`), fail-closed `CheckCompatibility` / `ValidateAppRole`, zero `set_config` overhead in `app_only`, bidirectional `ReconcilePostgresRLS` / `pangolin migrate reconcile-rls --mode=enforced|app_only`, and `UC-PGRLS-01`–`05` (catalogued in `tests/usecases/manifest.json` and `tests/quality/invariants.json`).
- **Custom & Parallel Scope Hierarchy Core SPI (`security/scope`, `security/policy`, `platform/settings`, `platform/features`, `platform/ratelimit`, `modules/apikey`, `modules/aiworkspace`, `modules/mcp`, `transport/http`)**:
  - Added multi-module `ScopeProvider` composition, Kahn priority DAG linearization (`Ancestry`), `InstancePriority`, `GovernanceOnly` / `InheritPermissions`, `ParallelDenyWins` / `ParallelPrecedenceOverride`, and `HardRestriction`.
  - De-hardcoded core modules from `org.*`: N-layer dynamic `platform/settings` chain, `security/policy.GrantAuthorizer`, `modules/apikey` `ScopePolicy` (`exact`/`subtree`/`allowlist`), `platform/features` ceiling intersection, `platform/ratelimit` `DimensionScope`, `modules/aiworkspace` dynamic ancestor resolution, `modules/mcp` `ScopeModeMultiScope`, and `transport/http.RouteScopeResolver`.
- **Public Testing Harness, Web/API/Streaming Boundaries & Resilient Outbound HTTP (`pangolintest`, `transport/http`, `platform/httpclient`, `transport/http/propagation/tokenexchange`)**:
  - Added `pangolintest` (real SQLite + Goose migrations + UOW + `security/policy` + fake clock/UID + HTTP client) with >=90% statement coverage.
  - Added `NewCORSMiddleware`, `NewCSRFProtector`, `NewVersionedRouterWithConfig` (`Path`/`Query`/`Header` single and combined modes, `AMBIGUOUS_API_VERSION`, `UnspecifiedPolicy`, `Vary`, OpenAPI 3.1 dedup), `SSEEndpoint`, `StreamUploadEndpoint`, and `StreamDownloadEndpoint`.
  - Added `platform/httpclient` (SSRF + DNS-rebinding guard, `TimerClock` retry + `Retry-After`, circuit breaker, timeout budget, `traceparent`, redaction) and stdlib RFC 8693 `transport/http/propagation/tokenexchange`.
- **AI Iron Cage, `pangolin check`, `--preset crud` & Capability Catalog (`tools/archguard`, `internal/scaffold`, `cmd/pangolin`, `docs/site`)**:
  - Added `EnforceAppArchitecture` (`APP_NO_SHADOW_PACKAGES`, `APP_ENTRYPOINT_INTEGRITY`, `HTTP_NO_UNBOUNDED_MUX_OR_SERVE`, `GOMOD_NO_COMPETING_STACK`, `DIRECTIVE_BUDGET_LOCK`, `AUTHZ_NO_RBAC_BYPASS`, `AUTHZ_ENDPOINT_REQUIRES_POLICY`).
  - Added `pangolin check [--json]` (including `archguard_test.go` anti-tamper), `pangolin new --postgres-rls=enforced|app_only`, scaffolded `modules/books/` starter (removing hardcoded `CHECK(scope_kind='tenant')`), 4 AI rule files (`AGENTS.md`, `CLAUDE.md`, `.github/copilot-instructions.md`, `.cursor/rules/pangolin.mdc`), `.githooks/pre-commit`, `pangolin upgrade runtime` AI rule sync, and `pangolin module add <name> --preset crud`.
  - Added tri-locale `getting-started/capability-catalog.md` (pinned in `llms.txt`), `fundamentals/uid.md`, and `reference/testing-harness.md`, plus `v0.10.0` updates across 9 existing tri-locale docs.

### Changed

- Updated `UC-CLI-04` (`tests/usecases/cli/cli_p1_uc_test.go` and `tests/usecases/manifest.json`) to test `--preset unknown` now that `--preset crud` is implemented.
- Added `pangolintest` to `framework_package_prefixes` in `tests/quality/standard.json` alongside 4 new `Fuzz*` targets, 2 T3 adversarial tests, and 1 T4 concurrency test.
- Included all `v0.9.2` `modules/pubkeyauth` live owner account liveness fixes and `check_go_get.py` worktree env isolation on `develop`.

## [0.9.2] - 2026-12-25

Security hotfix on `main` (`v0.9.1` -> `v0.9.2`) enforcing live owner account liveness across `modules/pubkeyauth` so suspended or inactive accounts can no longer pass device-key authentication or enrollment/rotation/challenge flows. Deprecated `modules/deviceauth` (retired in `v0.6.0`) is explicitly excluded. Zero database migrations, zero new third-party dependencies, and zero `pubkeyauth.Store` changes.
See [docs/release-notes/0.9.2.md](docs/release-notes/0.9.2.md) and [docs/evidence/v0.9.2.md](docs/evidence/v0.9.2.md).

### Fixed

- **Device-Key Owner Account Liveness (`modules/pubkeyauth`)**:
  - Wired `checkOwnerActive` across all 6 owner paths (`VerifyChallenge`/`VerifyChallengeRequest`/`VerifyHTTPRequest`, `IssueChallenge`, `ApproveEnrollment`, `ImportKey`, `ConfirmEnrollment`, and `RotateKey`) with anti-probing ordering: `!key.Revoked` -> Ed25519 signature verification -> live `Accounts` (and optional `Membership`) check -> `ConsumeChallenge` (never updating `last_used_at` on rejected auth).
  - `Verify` (`security/identity.Verifier`) maps inactive owners to `secid.ErrUnauthenticated` and preserves `ErrAuthorityUnavailable` / `scope.ErrAuthorityUnavailable` on authority outages.
  - Tightened `authorizeUserScope` to require non-empty trimmed `PrincipalUser` even when `authz != nil`.
  - Kept `GetKey`, `ListKeysForOwner`, `RevokeKey`, and `RevokeKeyWithReason` usable for suspended owners.
- **Worktree/Pre-Push Env Isolation (`scripts/check_go_get.py`, `scripts/check_release_versions.py`)**:
  - Cherry-picked parent `GIT_*` hook/worktree env sanitization (`3c8543c`) so running `.githooks/pre-push` from a worktree preserves annotated tags and bare mirrors.

### Changed

- **Fail-Closed `pubkeyauth.Config.Accounts` (`modules/pubkeyauth`)**:
  - `Config.Accounts` (`AccountChecker`, directly satisfied by `*modules/identity.Service`) is now required by default; `NewService` rejects untyped `nil` and typed-nil `Store`/`Accounts`/`Membership` values (`ErrAccountCheckerRequired`).

### Added

- `AccountChecker`, `AccountCheckerFunc`, `WithoutAccountCheck()`, optional `Config.Membership` (`scope.MembershipChecker`), `ErrAccountCheckerRequired`, `ErrOwnerInactive`, `ErrAuthorityUnavailable`, and `Service.RevokeOwnerKeys(ctx, authz, owner, reason) (int, error)` in `modules/pubkeyauth`.
- Frozen `v0.9.1` tri-locale Docusaurus snapshot (`docs/site/versions.json` + `version-0.9.1`, cherry-picked from `develop` as `f179485`).

## [0.9.1] - 2026-12-24

Supersedes and retracts `v0.9.0` (`retract v0.9.0` in root `go.mod` and all 8 publishable Go sub-modules), resolving the `go get` module zip failure caused by non-letter Unicode punctuation (`、` U+3001) in two `design/` document filenames, and adding end-to-end `go get` installability verification across CI and pre-push gates. Zero database migrations, zero dependency changes, and zero Go API changes from `v0.9.0`.
See [docs/release-notes/0.9.1.md](docs/release-notes/0.9.1.md) and [docs/evidence/v0.9.1.md](docs/evidence/v0.9.1.md).

### Fixed

- **Go Module Zip & `go get` Installability (`design/`, `go.mod`, 8 publishable sub-modules)**:
  - Renamed `design/panGOlin-framework_AI Agent、工具與 MCP 模組開發計畫.md` and `design/panGOlin-framework_MVC、Pages 與模組 Web 資源規劃書.md` to replace `、` (U+3001, rejected by Go's `golang.org/x/mod/module.CheckFilePath` during `modzip.Create`) with `及`, and updated all authority/ADR references.
  - Declared `retract v0.9.0` in root `go.mod` and all 8 publishable Go sub-modules (`modules/ai/openai`, `modules/identity/oidc`, `modules/mcp`, `modules/oidcserver`, `persistence/bob`, `persistence/ent`, `platform/blob/s3`, `platform/cache/redis`).

### Added

- **Real `go get` CI & Pre-Push Installability Gate (`scripts/check_go_get.py`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `scripts/local_ci.py`, `tests/verification/test_go_get_gate.py`)**:
  - Executes real `go get` in isolated `replace`-free consumer modules against a loopback Git Smart HTTP mirror of the candidate commit across Linux CI, Windows CI, release workflows, and root release-tag pre-push checks, proving module zip creation and cross-submodule `require` resolution for the root module and every publishable sub-module before tags are published.

## [0.9.0] - 2026-12-23

Deliver Nested UOW and immutable `domain.ValueObject` / `tools/vogen` (ADR22), optional headless `modules/oidcserver` sub-module (ADR23), optional `kernel/options` and `transport/http.Application` middleware assembly plus non-blocking `archguard.CheckMiddlewareOrder` (ADR24), optional MVC/Pages/static/views/webassets stack (ADR25), four-tier isolated AI Agent/tools/workspace/multi-org MCP stack (ADR26), optional `persistence/ent` sub-module, and downstream adoption hardening. Zero new third-party dependencies added to root `go.mod` (`filippo.io/edwards25519 v1.2.0` promoted from indirect to direct).
See [docs/release-notes/0.9.0.md](docs/release-notes/0.9.0.md) and [docs/evidence/v0.9.0.md](docs/evidence/v0.9.0.md).

### Added

- **Nested UOW & Immutable Value Objects (ADR22)**: `uow.Nested`, `ValueResource`, `NewManagedRoutingManager`, `ManagedFIFO`, `RollbackStatus`, `ForceRootRollback`, `domain.ValueObject`, `tools/vogen`, `statemachine.WithEventProjection` / `NewHistoryRecorder`, `events/outbox.NewPublisherWithAdmission`, `events/nats.CheckPayload`, and optional `uow.max_nested_{depth,count}` rules.
- **Optional OIDC Server (ADR23)**: publishable sub-module `modules/oidcserver` (additive tri-engine migration `4940001_oidc_records.sql`) with headless JSON interaction contracts, versioned admin API, optional MCP (`ProtectMCP`/`CheckMCPGrant`) and DCR, `identityadapter`, `upstreamoidc`, `database.CatalogMembership`, `ACRProvider`/`UserInfoClaimsProvider`, and cursor cleanup.
- **Optional Options & Middleware Assembly (ADR24)**: `kernel/options`, `transport/http.Application` (`Build`/`BuildAround`), `BindService`/`BindHandler`, and non-blocking `archguard.CheckMiddlewareOrder` (`pangolin middleware-check`).
- **Optional Web Resources & SSR (ADR25)**: `StartRootWithVisitor`/`WithRootVisitor`, `transport/http/webassets` (`os.OpenRoot` dev roots), stdlib `staticfiles` and `views`, `mvc`, `pages`, and HTML/Scoped HTML endpoints.
- **Optional AI, Tools, Workspace & Multi-Org MCP Stack (ADR26)**: `internal/jsonschema`, `modules/ai`, sub-module `modules/ai/openai`, `modules/aitools` (`4950001_aitools_approvals.sql`), sub-module `modules/mcp`, `modules/aiagent` (`4950002_aiagent.sql`), `modules/aiworkspace` (`4950003_aiworkspace.sql`), and `AI_MODULE_ISOLATION`.
- **Ent & Downstream Hardening**: publishable sub-module `persistence/ent` bound to UOW, `modules/identity` case-sensitive username policy (`4930002_identity_username_policy.sql`), `modules/accountimport`, delegated API key ceilings and creator auditing, startup shutdown participant registration, and pre-cancel stream notifications (`BeforeCancel`).

### Fixed

- Atomic persistence of login sessions and initial refresh tokens in `modules/identity`.
- Fast-fail nested writes across the full writer ancestry in `persistence/sqlite`.
- Retryable `503` Problem Details (`SERVICE_DRAINING`, `Retry-After: 1`) from `transport/http.ServerParticipant.Wrap` after quiesce.
- Release readiness fixes: `internal/jsonschema` and `modules/mcp` `go vet` warnings, `tests/usecases/kernel/{module,runtime}` optional startup-rule defaults, and `persistence/uow` coverage (92.63%).

## [0.8.5] - 2026-12-15

### Fixed

- `Manager.EffectivePermissions` and `GET /permissions/effective` now use the configured authorizer. Organization restrictions can hide a granted permission, and custom authorizers can allow registered codes independently of grants. Authorization failures abort the list without partial results.

No database migration is required when upgrading from v0.8.3. See the [release notes](docs/release-notes/0.8.5.md) and [verification results](docs/evidence/v0.8.5.md).

## [0.8.3] - 2026-12-15

### Fixed

- MySQL installations can add Organization and Jobs after the parent tables have moved to `utf8mb4_bin`. The runner applies two versioned compatibility migrations and can resume a failed Organization installation without rewriting migration history.
- PostgreSQL logins with only `pangolin_scope_authority` can resolve organization membership. Migration `3100005` grants read access to the tenant projection and uses RLS to limit catalog reads to enterprise and organization rows.
- New Organization projects can configure a separate metadata reader using `PANGOLIN_SCOPE_AUTHORITY_DSN`. The upgrade guide also covers SQLite with a single writer and an independent read-only pool.

Back up the database and stop affected MySQL writers before migrating. See the [release notes](docs/release-notes/0.8.3.md) and [verification results](docs/evidence/v0.8.3.md).

## [0.8.2] - 2026-12-14

Downstream adoption gap remediation and data-locking/pagination enhancements on top of `v0.8.1` ([ADR21](docs/adr/ADR21-v082-framework-gap-remediation.md)): enables checksum-verified out-of-order lower-version framework migration backfills by default alongside `CheckModulesCompatibility` full-set verification, defaults `application.Runner` authorization checks to `AuthzTimingInUOW` (before idempotency replay), introduces driver-neutral `database.RowLock` with truthful engine capabilities and PostgreSQL transaction-scoped `AdvisoryXactLock`, adds cursor/offset API key pagination (`ListPage` / `ListByCreatorPage` + additive index migration `4930001_apikey_list_indexes.sql`), and enforces strict `oidc.ValidateSubject` checks without silent `TrimSpace`. Zero new third-party dependencies in root `go.mod`.
See [docs/release-notes/0.8.2.md](docs/release-notes/0.8.2.md) for the full release notes and [docs/evidence/v0.8.2.md](docs/evidence/v0.8.2.md) for verification evidence.

### Added

- **Migration out-of-order application and required-set compatibility (`persistence/migration`)**: `New`/`NewPostgres` accept options `WithAllowOutOfOrder`, `WithTableNames`, `WithRequiredModules`, `WithLockKey`; new read-only `CheckModulesCompatibility` detects migrations missing below the highest applied version.
- **Runner authorization timing (`application`)**: `AuthzTiming` (`InUOW`, `BeforeUOW`, `BeforeAndInUOW`), `WithAuthzTiming`, and per-operation `CommandSpec`/`QuerySpec.AuthzTiming`.
- **Row locks and transaction advisory locks (`persistence/database`, `persistence/postgres`, `persistence/bob`)**: `RowLock`, `Dialect.RowLockClause`, `QuerySpec.Lock`, `EntitySelect.ForUpdate/ForShare/...NoWait/...SkipLocked`, write-guarded `Query`/`QueryRow` helpers, capability flags `RowLockWaitOptions`/`TransactionAdvisoryLock`, `postgres.AdvisoryXactLock`/`TryAdvisoryXactLock`/`AdvisoryXactKey`, and `bob.RowLockGuardMod`.
- **API Key pagination (`modules/apikey`, migration `4930001_apikey_list_indexes.sql`)**: `Service.ListPage`/`ListByCreatorPage` with bounded offset or scope-bound keyset cursors, status/mode filters, and `Store.ListPage`.
- **OIDC subject validation (`modules/identity/oidc`)**: `ValidateSubject` and `MaxSubjectLength`.

### Changed

- `migration` runners apply out-of-order migrations by default; pass `WithAllowOutOfOrder(false)` for strict ordering.
- `application.Runner` authorizes inside the UOW by default; use `AuthzTimingBeforeUOW` for the previous behavior.
- `apikey.Store` gains `ListPage`; custom stores must implement it.

### Fixed

- OIDC external subjects are no longer silently trimmed in `UnbindAccountLink`, `UnbindAccountLinkForGeneration`, or `DBStore` link operations; malformed subjects (padding, control characters, oversize, invalid UTF-8) are rejected with `ErrInvalid` at every entry point, including the IdP ID-token subject.

## [0.8.1] - 2026-12-14

Targeted patch release on top of `v0.8.0` fixing `modules/identity` sliding idle-timeout boundary and post-check session touching, preserving `modules/identity/oidc` `IssuerURL` trailing slashes for exact OpenID Connect Discovery 1.0 §4.3 matching, rendering the active CLI version in `pangolin new` scaffolded `README.md`, and syncing tri-locale `v0.8` documentation. Zero new third-party dependencies, zero new database migrations, and zero breaking API changes.
See [docs/release-notes/0.8.1.md](docs/release-notes/0.8.1.md) for the full release notes and [docs/evidence/v0.8.1.md](docs/evidence/v0.8.1.md) for verification evidence.

### Fixed

- **Identity Exclusive Idle-Timeout Boundary & Post-Check Session Touch (`modules/identity`, `modules/identity/database`)**:
  - Tightened `isSessionIdleExpired` to an exclusive sliding deadline (`now >= LastSeenAt + IdleTimeout`), aligning with absolute `ExpiresAt` expiry semantics (`!ExpiresAt.After(now)`).
  - Guarded `VerifySession`, `checkTokenAccountStatus`, and `Refresh` with upfront/pre-touch `ctx.Err()` checks and session/account ownership checks, and moved `Refresh`'s `Store.TouchSession` call after `IssueAccessToken` succeeds so rejected verifications or failed refreshes never extend `LastSeenAt`.
- **OIDC `IssuerURL` Trailing Slash Preservation (`modules/identity/oidc`)**:
  - Updated `normalizeAndSealProvider` to store `ProviderConfig.IssuerURL` verbatim after trimming surrounding whitespace (preserving trailing slashes required by OpenID Connect Discovery 1.0 §4.3 for issuers such as Auth0, Entra ID, or Keycloak).
  - Updated `HandleCallback` and `validateTicketAgainstProvider` to compare `IssuerURL` verbatim without stripping trailing slashes, closing exact-issuer mismatch bugs.
- **CLI Scaffold README Version Rendering & Tri-Locale Docs Sync (`internal/scaffold`, `docs/site`)**:
  - Replaced the hardcoded `0.1.0` string in `internal/scaffold/assets/common/README.md.tmpl` with `{{VERSION}}` rendered from `scaffold.Version`, covered by regression tests in `internal/scaffold/cli_test.go`.
  - Synced `v0.8` hardening guidance and independent sub-module `go get` install commands across all three documentation locales (`zh-Hant`, `en`, `ja-JP`).

## [0.8.0] - 2026-12-13

Delivers pre-`v1.0.0` security, transactional atomicity, concurrency fencing, and regression-prevention hardening across the framework: introduces creator-bound API keys with stable policy composition and worker credential revalidation (ADR16), hardens OIDC provider trust generations, whole-config revisions, non-reused provider incarnations, immutable `ExternalLink.LinkID` instance fences, and origin-scoped role ownership (ADR17, ADR18, ADR20), enforces Blob hard storage quotas, hard upload leases, late-write fence tombstones, and transactional `objectversioning/blob` prune tombstones, routes all standalone `security/policy/database` reads and writes under PostgreSQL `FORCE RLS` (ADR19), adds `postgres.ValidateAppRole` startup privilege/RLS verification, and consolidates cumulative verification with invariant traceability, historical cross-process upgrade checks, and 27 targeted source mutants. Maintains zero new third-party dependencies in root `go.mod` and keeps all `3000001`–`4910004` migrations immutable via additive migrations `4920001`–`4920009`.
See [docs/release-notes/0.8.0.md](docs/release-notes/0.8.0.md) for the full release notes and [docs/evidence/v0.8.0.md](docs/evidence/v0.8.0.md) for verification evidence.

### Added

- **Creator-Bound API Keys, Stable Policy Composition & Worker Revalidation (`modules/apikey`, `security/policy`, `security/scope`, `tenancy`, `modules/organization`, `modules/identity`, `platform/jobs`, migration `4920001_apikey_authority_mode.sql`, [ADR16](docs/adr/ADR16-apikey-creator-bound-and-policy-composition.md))**:
  - Added persisted `AuthorityModeIndependentService` / `AuthorityModeCreatorBound` modes (backfilling legacy keys to `independent_service`), `NewAuthorizer(AuthorizerConfig) (policy.Authorizer, error)`, `NewCreatorAuthority`, `CurrentKey`, `KeyPrincipalID`, `Revalidate`, `NewWorkerRevalidateRequest` (`LockRow: true`), and `Store.GetForShare` (PG/MySQL `FOR SHARE`, SQLite `ReadWrite` UOW serialization).
  - Added neutral `scope.MembershipChecker`, `identity.Service.CheckAccountActive`, `policy.PrincipalAuthorizer`, `policy.RestrictionChecker`, `policy.RulesExplicitlyDenied`, and `jobs.Job.CredentialID` with unified `ValidateEnqueueBinding`.
- **OIDC Trust Generation, Config Revision, Provider Incarnation, LinkID Fence & Multi-Origin Policy Roles (`modules/identity/oidc`, `security/policy`, `security/policy/database`, migrations `4920004`–`4920006`, `4920008`–`4920009`, [ADR17](docs/adr/ADR17-review-regression-boundaries.md), [ADR18](docs/adr/ADR18-review-5a4ca2e-fences.md), [ADR20](docs/adr/ADR20-review-8aa3c5b-fences.md))**:
  - Added `ProviderConfig.Generation`, `Revision`, and non-reused 128-bit `Incarnation` bound into `AuthState` and `LinkTicket`, `RotateProviderTrust`, `ErrIssuerChangeDenied`, and optimistic `Store.CompareAndSwapProvider(ctx, p, expectedRevision)`.
  - Added immutable `ExternalLink.LinkID`, per-instance `ExternalLink.RoleOrigin()`, `Config.LinkTx`, and `Store.VerifyLink` (enforced even when `RoleStore == nil`), blocking cross-account and same-account ABA races.
  - Added first-class `policy.RoleAssignment.Origin`, `SyncOriginRoles`, `UnassignRoleByOrigin`, stable origin lock rows (`4920006`), and explicit operator reconciliation for legacy pre-origin role assignments ([OIDC reconciliation guide](docs/guides/oidc-origin-reconciliation.md)).
- **Blob Hard Quotas, Hard Upload Leases, Late-Write Fence Tombstones & Transactional Version Prune (`platform/blob`, `platform/blob/database`, `modules/objectversioning/blob`, migrations `4920002`–`4920003`)**:
  - Added tri-engine quota ledger (`4920002`) with `quotas -> objects` lock ordering, `DefaultMaxObjectBytes` (64 MiB), `StateUploading` hard leases (`4920003`), `AbandonUpload`, `FinalizeOrphan`, `GCReport.Fenced`, atomic `Replace`, `OverwriteFromStaged`, and `objectversioning/blob.Registry.OverwritePolicy()`.
- **PostgreSQL App Role Startup Guard & Minimal Worker Enqueue Grant (`persistence/postgres`, migration `4920007_jobs_worker_enqueue.sql`)**:
  - Added `postgres.ValidateAppRole` / `(*Resource).ValidateAppRole` / `ErrUnsafeRole` / `WithOwnedSchemas` / `WithForceRLSTables` enforcing `NOSUPERUSER`, `NOBYPASSRLS`, no privilege-escalating role membership, no table ownership, and no tenant-wide permissive RLS policies.
- **Unified Verification Pipeline & Regression Governance (`scripts/`, `tests/integration/`, `tests/verification/`, `tests/quality/`)**:
  - Consolidated `m0`–`m7` and realtime into unified `scripts/verify.py` + `deploy/release/manifest.json`; adopted [regression prevention standard](design/panGOlin-framework_工程品質與防回歸驗證規範.md), `tests/quality/invariants.json` (11 invariants / 401 high-risk UCs), `scripts/regression_governance.py`, `scripts/usecase_evidence.py`, `scripts/history_regressions.py` (`v0.5.0` cross-process upgrade history), `scripts/regression_mutations.py` (27 targeted mutants), real `AppDB`/`WorkerDB`/`AdminDB` separation in `ucharness`, and `candidate/**` triggers in `ci.yml` / `docs.yml`.

### Changed

- **Controlled Pre-`v1.0.0` Breaking API & Store Consolidations**:
  - `modules/apikey`: `Config` requires explicit `DefaultMode` (and `CreatorAuthority` for `creator_bound`); `Service.Authorizer(base)` replaced by `NewAuthorizer(AuthorizerConfig) (policy.Authorizer, error)`; `Store` adds `GetForShare`.
  - `security/policy`: `*policy.GrantAuthorizer` unifies ancestor explicit-deny across User/Role/Tenant/System layers; `GrantStore` adds `SyncOriginRoles` and `UnassignRoleByOrigin`.
  - `modules/identity/oidc`: `CompleteUnboundCreate` returns `(CreateResult, error)` (`CreateAuthenticated` / `CreatePendingApproval`); provider updates must echo `Revision` and `Incarnation`; `Store.CompareAndSwapProvider` takes `expectedRevision`, adds `VerifyLink`/`CountProviderLinks`, and tightens `UpdateLinkSyncedRoles`/`DeleteLink` to `ExternalLink`.
  - `platform/blob` & `modules/objectversioning/blob`: collapsed optional extensions directly into mandatory `blob.MetadataStore` (with hard-lease `CompleteUpload(..., now, ...)`, `ClaimExpiredOrphan` fence, `AbandonUpload`, and `FinalizeOrphan`); `Stage`/`Overwrite`/`CollectOrphans` fail closed inside an active UOW; `BeforeOverwrite` and `PruneCleanup` require an active `ReadWrite` UOW (`PruneCleanup` checks shared version references and writes transactional `StateDeleting` tombstones instead of pre-commit physical deletes).
  - `modules/pubkeyauth`, `modules/webhook`, `modules/serialnumber`: tightened `pubkeyauth.Store.ConsumeChallenge` to require `expectedFingerprint`, unified `webhook.Store.FinalizeDelivery`, and embedded `settings.AtomicProvider` into `serialnumber.SettingsStore` (with `MigrateV050CountersStrict`).
  - `events/outbox`, `events/inbox`, `persistence/tenantdb`, `transport/http`: `outbox.Policy.Validate()` enforces `SendTimeout < Lease`; added `inbox.Receiver.ReceiveWithReject` + `nats.Delivery.Reject`, `tenantdb.RouterConfig.RequireDedicated`, and OpenAPI 3.1.0 path normalization/collision checks (`RouteMeta.SuccessStatus`, `Responses`, `ExcludeFromOpenAPI`, `OpenAPIPath`).

### Fixed

- **Standalone Policy Store PostgreSQL FORCE RLS (`security/policy/database`, [ADR19](docs/adr/ADR19-policy-store-standalone-rls.md))**: Routed all `security/policy/database.Store` reads and writes through `withExec` so standalone operations outside a business UOW run in a short store-owned transaction carrying trusted `scope.Current` RLS settings and commit atomically across all three engines.
- **Cross-Module Concurrency, Lifecycle & Guardrail Hardening**: Fixed DI singleton construction isolation from request scope cancellation/values (`kernel/di`), `Fake.Advance` re-entrant time regression and Stop/Reset tick draining (`kernel/clock`), serialized Redis lock lease Renew/Release (`platform/cache/redis`), `settings/database` `ErrTxClosed` and `SetRollbackOnly` on UOW error/panic, MySQL Read Committed short transactions for webhook queue scans, `tools/archguard` `OR`-tautology/`UNION` soft-delete and `.Begin()`/`.Conn()`/`.Acquire()`/`pgx.Connect*`/`QueryRowContext` detection, and `ucharness` PostgreSQL role pool `MaxConns=12` sizing.

## [0.7.1] - 2026-12-09

Supersedes `v0.7.0` (`retract v0.7.0` in root `go.mod` and all 4 publishable Go sub-modules), introduces a unified DI-injectable clock (`kernel/clock`) with host built-in Singleton injection, eliminates all wall-clock and SQL `now()` bypasses across production code and tests, adds 5 static anti-bypass clock rules in `tools/archguard`, and hard-locks strict two-stage release publishing in `.githooks/pre-push`. Zero new database migrations.
See [docs/release-notes/0.7.1.md](docs/release-notes/0.7.1.md) for the full release notes and [docs/evidence/v0.7.1.md](docs/evidence/v0.7.1.md) for verification evidence.

### Added

- **Unified DI-Injectable Clock (`kernel/clock`, `kernel/di`, `kernel/module`, `kernel/runtime`, `kernel/app`, [ADR15](docs/adr/ADR15-injectable-clock-and-enforcement.md))**:
  - Added zero-internal-dependency `kernel/clock` with dual-layer interfaces (`Clock` and `TimerClock`), production singleton `clock.System()`, deterministic thread-safe `*clock.Fake` (O(1) fast-forward tickers, chronological `Advance`/`Set`, `WaitForWaiters`, DST helpers, and `clock.NewSentinelFake()` at `2099-01-01T00:00:00Z`), `clock.Func`, `clock.Effective`/`EffectiveTimer`, and `clock.Since`/`Until`.
  - Added `module.Composition.ProvideBuiltIn` and `kernel/di` clock helpers (`ClockKey`, `TimerClockKey`, `ProvideClock`, `ReplaceClock`, `ResolveClock`, `ResolveTimerClock`); `kernel/runtime` (`Options.Clock`) and `kernel/app` (`app.WithClock`, `app.OnReady`) automatically provide `clock.Clock` and `clock.TimerClock` to all modules without boilerplate `DependsOn`, with audited `Replace`/`ReplaceContract` tracking.
- **Static Clock Anti-Bypass Guardrails (`tools/archguard`, `internal/scaffold`)**:
  - Added 5 zero-dependency AST/SQL rules (`CLOCK_NO_DIRECT_WALL_CLOCK`, `CLOCK_NO_DIRECT_SLEEP_OR_TIMER`, `CLOCK_NO_INLINE_SYSTEM_CLOCK`, `CLOCK_NO_SQL_WALL_CLOCK`, `TEST_NO_WALL_CLOCK_WAIT`) plus dynamic nested Go sub-module discovery (`DiscoverNestedGoModules`), enabled across the entire framework self-check and by default in `pangolin new` generated projects.
- **Two-Stage Release Pre-Push Hard Locks (`scripts/local_ci.py`, `scripts/check_release_versions.py`)**:
  - Enforced fail-closed pre-push locks blocking deletion/movement of published `v*` / `<submod>/v*` tags, forbidding pushing `main` together with release tags, requiring release tag commits to exist on remote `origin/main` first, and preventing >3-tag pushes alongside a root release tag (avoiding GitHub Actions' 3-tag workflow skip limit).

### Changed

- **Full-Repository Clock Unification & SQL `now()` Parameterization**:
  - Unified all 30 existing `func() time.Time` clock options/fields onto `clock.Clock` and wired all 17 previously hardcoded/partial components (`events/*`, `platform/*`, `persistence/*`, `security/*`, `modules/*`, `observability`, `internal/testkit/idp`, `internal/scaffold`).
  - Parameterized all 23 DML SQL `now()` calls in `events/postgres` (14) and `platform/jobs/postgres` (9) with `s.clock.Now().UTC()`.
  - Retracted `v0.7.0` (`retract v0.7.0`) in root `go.mod` and all 4 publishable sub-module `go.mod` files.

### Fixed

- **Eliminated Wall-Clock Timing Flakiness in Test Suites**:
  - Replaced hardcoded wall-clock `time.Sleep` and arbitrary command deadlines in `tests/usecases/` (`cli`, `platform/jobs`, `kernel/app`, `platform/cache`, `security/authn`, `platform/lock`, `platform/settings`) with `*clock.Fake` (`clock.NewSentinelFake()`), `app.OnReady`, and channel synchronization.

## [0.7.0] - 2026-12-08

Aligns six active database stores with `persistence/uow` transactions, resolves real-world OIDC and identity session bugs, introduces standardized Base62 API keys integrated with `platform/settings`, and delivers enterprise upgrades across `modules/identity`, `modules/identity/oidc`, `security/policy`, `modules/pubkeyauth`, `modules/apikey`, and `platform/audit` with zero new third-party dependencies in root `go.mod` and additive tri-dialect migrations `4910001`–`4910004` (keeping all `3000001`–`4900002` migrations immutable and reserving `5000000+` for user applications).
See [docs/release-notes/0.7.0.md](docs/release-notes/0.7.0.md) for the full release notes and [docs/evidence/v0.7.0.md](docs/evidence/v0.7.0.md) for verification evidence.

### Fixed

- **UOW Transaction Alignment Across 6 DB Stores (`modules/identity/database`, `modules/identity/oidc`, `modules/pubkeyauth/database`, `modules/apikey/database`, `security/keyring/database`, `platform/settings/database`)**:
  - Wired all six DB stores to participate automatically in active `persistence/database.Current(ctx)` UOW transactions, eliminating SQLite `MaxOpenConns(1)` deadlocks inside UOW callbacks and ensuring atomic cross-module rollback; `platform/settings/database` defers invalidation publish until `uow.Committed`.
- **OIDC `RequireApproval` Missing `ExternalLink` (`modules/identity/oidc`)**:
  - Fixed `CompleteUnboundCreate` to persist `ExternalLink` before returning `ErrAccountPending`, so post-approval logins match the existing link and sync group roles immediately.
- **Kept-Session Access Token Continuity & Password Verification Cap (`modules/identity`)**:
  - Fixed `checkTokenAccountStatus` so an existing access token belonging to a kept session (`KeepSessionID` in `ChangePassword` / `RevokeAllOtherSessions`) remains valid while `sess.AccountRevision == acc.Revision` and `claims.AccountRevision <= acc.Revision`, while sessionless JWTs (impersonation) and non-kept/revoked sessions stay strictly invalidated.
  - Enforced the 1024-byte `VerifyPassword` input cap ahead of the empty-hash fast path so oversized passwords are rejected uniformly even for passwordless/OIDC-only accounts.
- **MySQL 8.4 `UPDATE ... SET` Evaluation Order (`modules/pubkeyauth/database`)**:
  - Ordered `revoke_reason` and `revoked_at` assignments ahead of `revoked` in `RevokeKeyWithReason` so MySQL's left-to-right `SET` evaluation preserves first-revocation metadata accurately.
- **Database Session Teardown Concurrency Race (`persistence/database`)**:
  - Serialized `(*session).Commit`, `Rollback`, and `finish` under `txMu` with a private background-derived transaction context (canceling `rawCancelTx` only after `s.tx` has ended synchronously), eliminating a Go stdlib `database/sql.(*Conn).grabConn` nil-pointer panic when `Conn.Raw(ErrBadConn)` raced `tx.awaitDone()` under concurrent context cancellation.
- **Local CI Tooling Memory & Targeted Package Execution (`scripts/local_ci.py`, `scripts/contracts.py`, `scripts/test_runner.py`, `.github/workflows/ci.yml`)**:
  - Converted coverage profile digesting and merging to streaming I/O to prevent OOM on large profiles, wired `--pkg` directly into `go-linux-ci` for fast targeted 3-DB debugging, and surfaced failing Windows test output directly in `ci.yml` logs.

### Added

- **Account Lifecycle, Optional Email & Dynamic Session Policies (`modules/identity`, `modules/identity/database`, migration `4910001_identity_optional_email.sql`)**:
  - Added `AllowOptionalEmail` (multi empty-email coexistence with safe FK-preserving SQLite 12-step table rebuild), `UpdateProfile` / `AdminUpdateAccount` (preserving `Revision`), `DeleteAccount` + `OnAccountDeleted`, `ResetPassword` / `ResetPasswordSystem`, `RegisterRequest.InitialState`, `CreateExternalAccountWithOptions`, dynamic `TTLResolver`, `IdleTimeout`, `SessionTouchInterval` (`TouchSession`), and custom `Config.Permissions`.
- **Enterprise OIDC & Account Link Management (`modules/identity/oidc`, migration `4910002_oidc_enterprise.sql`)**:
  - Added `AllowPrivateNetworks` / `AllowLoopback`, per-provider TLS (`CAPEM`, `InsecureSkipVerify`, `HTTPClientForProvider`), `AllowedGroups`, `RegistrationMode`, pluggable `StateStore`, `PeekLinkTicket`, `CompleteUnboundBindForAccount`, `ListAccountLinks`, and `UnbindAccountLink`.
- **Policy Role Queries & Cascade Delete (`security/policy`, `security/policy/database`)**:
  - Added zero-migration `GetRoleByName`, `RoleHolderCounts`, `RoleHolders`, `ListRoleAssignments`, atomic `DeleteRoleCascade`, and `WithPermissionCodes` across both `MemoryGrantStore` and `policydb`.
- **PubKeyAuth Operational Metadata & Compatibility (`modules/pubkeyauth`, `modules/pubkeyauth/database`, migration `4910003_pubkeyauth_revoke_meta.sql`)**:
  - Added `RevokeKeyWithReason` (`RevokeReason` / `RevokedAt`), `ListKeysForOwner`, `GetEnrollmentForViewer`, `AllowPaddedBase64`, `AllowEmptyDeviceLabel`, and `PermissionManage`.
- **Standardized Base62 API Keys, Settings Integration & Revocation Metadata (`modules/apikey`, `modules/apikey/database`, `platform/settings`, `platform/definitions`, migration `4910004_apikey_revoke_reason.sql`)**:
  - Adopted industry-standard `<prefix><random>` unbiased Base62 (`[0-9A-Za-z]`) format with `<prefix><random[:8]>` display hints (preserving backward verification and zero-downtime `Rotate` for existing keys), hierarchical prefix/length configuration via `platform/settings` + `platform/definitions` (with `DisallowUserLayer` / lock enforcement), `RevokeWithReason`, `ListByCreator`, `Config.AllowEmptyName`, `Config.Permissions`, and `FuzzValidatePrefixAndSettingsParsing`.
- **Audit Archival Dry-Run & Offline Chain Verification (`platform/audit`)**:
  - Added zero-migration `PreviewArchiveBefore`, `ChainReport.ArchivedThroughSeq` / `ArchivedArchiveID`, and `VerifyArchiveChain` for end-to-end verification across sequential archives and live records.

### Changed

- **Pre-`v1.0.0` Store Interface Evolutions**: Extended `modules/identity.Store`, `security/policy.GrantStore`, `modules/pubkeyauth.Store`, and `modules/apikey.Store` with the new query and lifecycle methods above (all built-in framework DB and Memory stores updated in lockstep).

## [0.6.0] - 2026-12-07

Introduces **`modules/pubkeyauth`** (implementing **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment** following **RFC 10027 Section 6.1.16 Request Initiation Verification**), formally deprecates legacy **`modules/deviceauth`**, and delivers four orthogonal extension layers for **`platform/audit`** and **`platform/audit/http`** via additive migrations `4900001_pubkeyauth.sql` and `4900002_audit_v060.sql` without modifying any previously released migrations (`3000001`–`4800035`).
See [docs/release-notes/0.6.0.md](docs/release-notes/0.6.0.md) for the full release notes and [docs/evidence/v0.6.0.md](docs/evidence/v0.6.0.md) for verification evidence.

### Added

- **Public-Key Challenge-Response Authentication with Out-of-Band Enrollment (`modules/pubkeyauth`, `modules/pubkeyauth/database`, `security/identity`, migration `4900001_pubkeyauth.sql`)**:
  - New pure-stdlib (`crypto/ed25519`) authentication module implementing out-of-band Ed25519 public-key enrollment with **NO confirmation code generated or returned at registration** (`StartEnrollment`), OpenSSH `SHA256:...` fingerprint, `Hostname`/`Label`/`RegisteredFrom`/`RegisteredFromTrusted`, configurable `ApprovalURLBuilder` (default `?handle=<handle>`), `PollIntervalSeconds`, and `ExpiresInSeconds`.
  - **RFC 10027 Section 6.1.16 (Request Initiation Verification)**: authenticated browser `ApproveEnrollment` requires no code input in the browser; when account policy sets `RequireConfirmCode: true`, the server generates a one-time confirmation code at approval time (persisting only its SHA-256 hash), transitions the enrollment to `awaiting_confirmation`, and returns the plaintext code ONCE to the browser for the user to enter into the CLI/desktop client via `ConfirmEnrollment` (constant-time SHA-256 verification, atomic brute-force lockout, typed `*InvalidCodeError{AttemptsLeft}` wrapping `ErrInvalidCode`).
  - Manual public-key import (`ImportKey`) allowing authenticated users to bind Ed25519 public keys directly without browser polling.
  - Configurable `Protocol` (`Audience`, `ChallengeDomain`, `RequestDomain`, `RotationDomain`, 3 `HeaderNames`, and `ChallengeEncoding`/`SignatureEncoding`) supporting single-use 32-byte server challenges (`IssueChallenge`, no `challenge_id` on wire) and NUL-delimited, audience-bound Ed25519 verification for control channels (`VerifyChallenge`, `VerifyChallengeRequest`) and HTTP management APIs (`VerifyHTTPRequest`, verifying signature BEFORE consuming the challenge and restoring `r.Body`).
  - Audience-bound dual-proof `RotateKey` (with burned rotation proofs and fingerprint CAS), `ListKeys`/`GetKey`/`RevokeKey` (with `OnRevoked` hook), `PruneExpiredChallenges`, client signing helpers (`SignChallenge`, `SignChallengeRequest`, `SignHTTPRequest`), and `security/identity.Verifier` (`PublicKeyKind = "pubkey"`, `MethodPublicKey = "pubkey"`).
  - Full PostgreSQL 18.7 (`FORCE RLS`), MySQL 8.4 (`utf8mb4_bin`), and SQLite (`CHECK` constraints) persistence, native `FuzzVerifyChallengeAndHTTPRequest`, adversarial/concurrency tests, 3-DB portability coverage, black-box use cases, and tri-locale documentation (`zh-Hant` / `en` / `ja-JP`).
- **Four-Layer Orthogonal Extensions for `platform/audit` & `platform/audit/http` (migration `4900002_audit_v060.sql` in `ChainMigrationsFor`)**:
  - **Core layer**: `Record.Extra` and `StoredRecord.Extra` implementing `domain.HasExtraProperties` (`domain.ExtraProperties` + `WithExtensionManager` under `audit.ExtensionEntityType = "audit.record"`), fail-closed sensitive-key guard (`ErrSensitiveExtraKey`, `WithSensitiveKeys`, `WithExtraRedactor`, `WithMaxExtraBytes`), context-aware `WithEnricher`, and same-transaction `WithWriteHook`.
  - **Indexing, query & export layer**: cross-3-DB B-Tree index side-table `pangolin_audit_record_attributes` populated via `WithIndexedProperties(...)` and cleaned automatically by `ArchiveBefore`, `QueryFilter` multi-action `Actions []string`, exact attribute filtering `Attributes map[string]string`, monotonic `seq` keyset `Cursor` and `Order` (`OrderAsc`/`OrderDesc`), `ExportWithCursor`, and `WithCSVExtraColumns(...)` (with CSV formula neutralization).
  - **Pluggable hash-chain layer**: `ComputeEntryHash` remains bit-for-bit identical to `v0.5.1` (`pangolin-audit-v2`) when `Extra` is empty and upgrades to `pangolin-audit-v3` with canonical key-sorted JSON when non-empty; added `WithEntryHasher`, `WithGenesisHash` (including `""`), and `WithLegacyVerifyHashers` for pre-existing chains.
  - **HTTP customization layer**: `platform/audit/http.NewHandler` options `WithNextCursorHeader`, `WithActionQueryParam`, `WithFilterParser`, and `WithRecordProjector`.

### Deprecated

- **`modules/deviceauth` & `modules/deviceauth/database`**: Formally deprecated in favor of `modules/pubkeyauth` (retained compiling with existing tests for `v0.5.1` backward compatibility; marked `// Deprecated:` in Go doc comments, READMEs, and tri-locale active docs).

### Fixed

- Restored `docs/site/versions.json` listing all 5 frozen documentation snapshots (`0.5.1`, `0.4.0`, `0.3.0`, `0.2.0`, `0.1.0`).

## [0.5.1] - 2026-12-06

Comprehensive full-repository security, correctness, and testing-standard hardening patch release for **panGOlin Framework v0.5.x**, resolving all verified audit findings across **both `v0.5.0` and pre-`v0.5.0` (`v0.1.0`–`v0.4.0`) modules**, adding backward-compatible additive migrations `4800009`–`4800035` without mutating any previously released migration (`3000001`–`4800008`), fixing all tri-locale `v0.5.0` documentation API examples (with standalone Go compilation in `scripts/check_docs_imports.py`), and raising the engineering quality gate to a 7-dimension standard (`tests/quality/standard.json` + `scripts/test_quality_gate.py`, overall raw coverage ≥ 92.00%, every framework package ≥ 90.00%, 22 Go native `Fuzz*` targets, 11 `Benchmark*` suites, and real 3-DB portability in CI).
See [docs/release-notes/0.5.1.md](docs/release-notes/0.5.1.md) for the full release notes and [docs/evidence/v0.5.1.md](docs/evidence/v0.5.1.md) for verification evidence.

### Fixed

- **SerialNumber & Sequence Counter (`modules/serialnumber`, `modules/serialnumber/http`, `platform/sequence`, migration `4800009_sequence_v051.sql`)**:
  - Added static finite-state within-tier injectivity proofs (`AMBIGUOUS_DISK_SYMBOLS`) rejecting ambiguous variable-width custom disks, literal-mediated collisions, and dynamic-segment split variable-width groups at compile time.
  - Replaced greedy `parseStartOffset` with exact bounded bottom-up dynamic programming; normalized trimmed `SegmentField.Source` and stripped ignored `Symbols` on non-custom disks; rejected duplicate JSON keys in `Segment.UnmarshalJSON`.
  - Replaced delimiter-joined `CounterKey` hashing with canonical big-endian length-prefixed SHA-256 and widened `StructureHash` from 32-bit (8 hex) to 96-bit (24 hex, max `CounterKey` 125 <= 128 chars).
  - Hardened `SaveDispenser`/`DeleteDispenser`/`loadLayer` with serialized writes, seqlock double-check reads, server-owned monotonic `TierEpoch` (`SerialNumber:MaxEpoch:<name>` preventing Host→Tenant override & delete+recreate collisions), overflow-safe `CapacityWarningEvent` ceiling calculation, and `MaxBatchSize` / `MaxBytesReader` / compile complexity caps.
  - Added `PermissionManageGlobal` for `?layer=global` HTTP routes, strict `?layer=`/`page`/`page_size` validation, sanitized HTTP errors, and overflow-safe pagination in `ValueSourceRegistry.ListValues`.
  - Guarded PostgreSQL, MySQL 8.4, and SQLite sequence increments against `int64` overflow (`value <= MaxInt64 - count`, plus SQLite `typeof(value) = 'integer'`), switched MySQL to deadlock-free single-statement `ON DUPLICATE KEY UPDATE` + `LAST_INSERT_ID`, enforced Host scope in `NextBatchHost`, and added `4800009_sequence_v051.sql` (PG Host-scope RLS + MySQL `utf8mb4_bin`).
- **Per-Tenant DB Routing & UOW (`persistence/uow`, `persistence/tenantdb`, migration `4800014_tenantdb_v051.sql`)**:
  - Fixed `NewRoutingManager` so nested `uow.Required` matches owning manager instead of failing with `UOW_RESOURCE_MISMATCH`, and released resolved resources on pre-`Begin` rejections.
  - Removed premature `handle.Release()` from `leasedTx.Commit` (preventing PostgreSQL `pgxpool.Pool.Close()` deadlock on evicted pools) and forwarded `Flush`, `BeforeCommit`, `Prepare`, and `CommitFailureOutcome`.
  - Hardened `PoolCache` against post-`Close` leaks, `EvictTenant` races, and active-before-idle eviction, and added per-key singleflight deduplication in `Acquire` so concurrent cold opens build a single pool (`UC-TDB-03`); normalized `driver` aliases; verified exact `TenantID` equality; added `4800014_tenantdb_v051.sql` (MySQL `utf8mb4_bin`).
- **Context Propagation, Dynamic Definitions, ExtraProperties & ArchGuard (`transport/http/propagation`, `platform/definitions`, `domain`, `tools/archguard`, migration `4800013_definitions_v051.sql`)**:
  - Made `propagation.Middleware` fail-closed by default (`AllowMissingHeader: false`), rejected duplicate/blank `X-Pangolin-Context` headers, stripped the header before `next`, enforced key state/expiry/HS256 strength/Ed25519 public-key verification, validated `CallerService`/`IssuedAt`/`ExpiresAt`/TTL/`Principal.Kind`/`Actor`, verified tokens once per request, and guarded `(*Signer)(nil).Sign`.
  - Switched `definitions/database.ApplyNamespaceChanges` to dialect-native atomic UPSERT, rejected cross-service `(Kind, Name)` definition collisions across `PublishNamespace`, `ApplyNamespaceChanges`, and `CompositeDefinitionReader.Read` (`UC-DEF-01`), added `4800013_definitions_v051.sql` (MySQL `utf8mb4_bin`), computed `CompositeDefinitionReader` fingerprint directly from loaded entries with deep cloning, and canonicalized `SettingMetadata.Default` and `AllowedScopeKinds`.
  - Fixed `domain.ExtraProperties` `float64(1<<63)` → `MinInt64` overflow, `float32`/`json.Number` `NaN`/`Inf` validation bypass, normalized values passed to custom `Validator`, exact `PropInt64` bounds above $2^{53}$, deep cloning of typed slices/maps and `PropertyDefinition`, key trimming, and trailing JSON rejection.
  - Enhanced `tools/archguard` to recognize embedded `module.Base`, multi-module packages, `AddAndExport*`, generic/variable export tokens, subpackage exports, local package-name resolution, BFS reachability for dead cycles, tightened `MODULE_BRIDGE_ISOLATION`, and automatic `go.mod` module path detection.
- **StateMachine, ObjectTags, ObjectVersioning & Blob (`platform/statemachine`, `modules/objecttags`, `modules/objectversioning`, `platform/blob`, migration `4800010_objectversioning_v051.sql`)**:
  - Enforced tenant ownership in `statemachine.CanFire`/`PermittedTriggers` and fail-closed empty tenant / infra authorizer errors / `uow.Fail` on mid-transition hook errors, plus stricter `Build()` validation.
  - Enforced full `(tenant_id, scope_kind, scope_id)` owner isolation in `objectversioning` (`4800010_objectversioning_v051.sql` + `Store` interface), switched `UpsertLabel` to native atomic UPSERT, closed `GET /diff` path IDOR, hardened `Canonicalize`/`Diff` (trailing JSON, exact decimal normalization, typed keys, duplicate-key fallback, strict weak order, nested wildcard rules), guarded SQL `Prune` deletes against TOCTOU and invalid policies/duration overflow, and fixed `Reconcile` soft-delete precedence.
  - Enforced `VisibleFilter` (`DataAccessScope`) directly inside `objecttags.Service.{AssignTags,ReplaceTags,UnassignTags}` (`UC-TAG-02`) as well as `GET`/`PUT /object-tags/objects/{type}/{id}`, escaped SQL `LIKE` wildcards (`ESCAPE '!'`), renamed `PredicateSQL` alias to `_pg_ot_l`, deduplicated `Search.ObjectTypes`, chunked `IN (...)` queries, verified grant owner/action in `objecttags/sharelink`, and fixed MySQL `RowsAffected == 0` in `UpdateTag`/`MarkDeleting`.
  - Fixed fail-open `*sql.DB` fallback on UOW boundary errors across `objecttags`, `objectversioning`, and `blob`; blocked `platform/blob` container `".."` path escape, enforced RLS in `blob.Store.Usage()`, ordered `Overwrite` before `Commit` with atomic `MarkDeletingIfCommitted`, reclaimed blob metadata quota in `objectversioning/blob.PruneCleanup`, and sanitized HTTP errors with `MaxBytesReader`.
- **Workflow & ProcessManager (`modules/workflow`, `modules/processmanager`, migrations `4800011_workflow_v051.sql` & `4800012_processmanager_v051.sql`)**:
  - Fixed `Suspend`/`Resume` bypassing `WaitForEvent`/`WaitUntil`, deep-copied `StepOnce` tx state to prevent `handleStepFailure` clobbering `Suspend` or compensating rolled-back steps, enforced exact owner scope in `StepOnce`, fixed suspended-tenant deferral, serialized `PublishEvent`/`WaitForEvent` with `FOR UPDATE SKIP LOCKED` retry, tracked `CompensatedSteps` and compensation failures, wrapped reads/failure updates in UOW, fixed `StepBack` reset & backoff shift overflow, and added `4800011_workflow_v051.sql`.
  - Fixed `processmanager` `ScheduleTimeout` actor/owner binding from `scope.Current(ctx)` and post-commit detached `CancelTimeout` (preventing UOW poisoning with real `jobs/database.Store`), enforced non-empty `env.TenantID` & full owner scope isolation (`4800012_processmanager_v051.sql`), verified `TimeoutJobDefinition` `p.JobID == j.ID`, and bounded `Store.List`.
- **Documentation API Consistency & Compile Gate (`docs/site`, `scripts/check_docs_imports.py`)**:
  - Corrected all 6 tri-locale `v0.5.0` feature doc pages (18 files across `zh-Hant`, `en`, `ja-JP`) to match actual exported APIs and upgraded `scripts/check_docs_imports.py` to compile-check all standalone `package example` Go blocks in active docs. Replaced `v0.5.0` active docs directly with `v0.5.1`.
- **Pre-`v0.5.0` Kernel, Application, HTTP & Observability (`kernel/{di,module,runtime,vfs,config}`, `application`, `transport/http`, `observability`)**:
  - Hardened `transport/http` `ClientResolver` (trusted-proxy / `X-Forwarded-For` / `Forwarded` / port parsing), `DecodeStrictJSON` (`null` / trailing tokens / `MaxBytesReader` 413), single-tenant duplicate header rejection, `VersionedRouter` defensive cloning, and `SPAHandler` prefix/path traversal guards.
  - Hardened `kernel/{di,module,runtime,vfs,config}` lifecycle rollback, overlay path confinement, and config validation; tightened `application` authorization checks and attached `operation_id` as an OpenTelemetry span attribute in `observability.Start` (`UC-OBS-01`) alongside label/redaction bounds.
- **Pre-`v0.5.0` Persistence Core & 3-DB Engines (`persistence/{bob,postgres,mysql,sqlite,database,idempotency,migration,seed,datafilter}`, migrations `4800016` & `4800018`)**:
  - Fixed SQL `OR` precedence isolation bypass in `persistence/bob` (wrapping user predicates cleanly alongside tenant/scope filters).
  - Hardened `persistence/database` (`BuildOptimisticUpdate`/`BuildInsert` owner-column guards, `TimestampParam`, row/cursor drain before unlock, `session.Release`, wrapped `IsUniqueViolation`), `persistence/postgres` row draining, `persistence/mysql` enforced `ClientFoundRows=true`/`ParseTime=true`/`Loc=UTC`, and `persistence/sqlite` strict `_foreign_keys=1` + write serialization.
  - Hardened `persistence/idempotency` (`4800018_idempotency_v051.sql` MySQL `utf8mb4_bin`, schema bounds, `RowsAffected == 1`, exact case matching), `persistence/migration` (`runner.go` `minimum <= minima[dep]` for forward-only additive patches, `4800016_scope_catalog_v051.sql` dynamic FK drop + `utf8mb4_bin`, DB-scoped MySQL `GET_LOCK`, and persistent SHA-256 checksum verification rejecting tampered already-applied migrations via `UC-MIG-06`), `persistence/seed` concurrent unique-violation isolation, and `persistence/datafilter` registered interface matching.
- **Pre-`v0.5.0` Security, Tenancy & Organization (`security/{authn,identity,keyring,policy,scope}`, `tenancy`, `modules/organization`, migrations `4800015`, `4800017`, `4800024`, `4800025`)**:
  - Added `scope.Clear(ctx)`, `identity.RegisterContextCleaner` (wired by `tenancy` and `persistence/uow` `Detach`), and hardened `Impersonator.Impersonate` against stale scope/tenant/UOW leaks, whitespace/wildcard IDs, and cancellation.
  - Hardened `security/authn` (unpoisonable JWKS single-flight, `KeyRingJWT` active/retiring state whitelist & key zeroization), `security/keyring` (`AlgAES256GCM` validation, v2 length-prefixed AAD, `4800024`), and `security/policy` (user/role explicit `Deny` precedence, `policydb` UOW routing + native UPSERT + PG `FORCE RLS` `4800025`, HTTP authz-before-decode + 413 handling).
  - Hardened `modules/organization` (`Store.Authorize`/`Parent` fail-closed, `current != b` binding verification, `NewModuleWithTenantProvider`, `Resume()` valid-owner verification, `user`-only principals, Enterprise `FOR UPDATE`, MySQL/SQLite persistent `ownerless` triggers & `utf8mb4_bin` in `4800017`, MySQL `tenancy` `utf8mb4_bin` in `4800015`).
- **Pre-`v0.5.0` Auth Modules (`modules/identity`, `modules/identity/oidc`, `modules/apikey`, `modules/deviceauth`, migrations `4800027`–`4800030`)**:
  - Hardened `modules/identity` (atomic `UpdateLastTOTPStep` anti-replay, `pending_totp_secret_enc`, `/me/*` impersonation block, `@` username guard, `account_revision`/`mfa_verified` on sessions & refresh tokens with `FOR UPDATE`, actor status + mandatory impersonation audit, dummy Argon2id timing guard, `4800027`) and `modules/identity/oidc` (`email_verified` + ownership check, SSRF-safe default `HTTPClient`, `ErrLinkNotFound`, `synced_roles_json`, native UPSERT, `4800028`).
  - Hardened `modules/apikey` (`Rotate` creator-ceiling + CAS + expiry/revoke guards, explicit/ancestor deny in `keyAuthorizer`, constant-time compare, atomic `NotifyExpiring`, `4800029`) and `modules/deviceauth` (`confirm_code_hash` redaction + brute-force lockout, fail-closed `authz`/self-service, foreign-scope revoke fix, `RotateKey` fingerprint CAS + burned rotation proofs, nonce TTL/pruning, duplicate `X-Device-*` rejection, `4800030`).
- **Pre-`v0.5.0` Events, Realtime, Jobs/Cron & Audit (`events/*`, `modules/realtime/*`, `platform/jobs/*`, `platform/audit/*`, migrations `4800019`–`4800023`)**:
  - Hardened `platform/audit` (`pangolin-audit-v2` length-prefixed hash with `IsBoundary`/`BoundaryMeta`, single read-only tx `VerifyChain` checking `chain_heads`/`archives.last_hash`/unlinked rows and returning `audit.ErrTampered` alongside `ChainReport{Valid: false}` via `UC-AUD-03`, PG `FORCE RLS` + UOW participation, monotonic timestamps + strict prefix `ArchiveBefore`, deadlock-free MySQL X-lock, CSV formula neutralization, `4800022`–`4800023`).
  - Hardened `platform/jobs` (Cron enqueue-first, `max(fireAt, now)` deadline, ring-buffer misfire, parser overflow/`7-7`/DST/2104/hashed `dispatchKey`, atomic `Finish` CASE, lock-ordered `Purge`, SQLite `BEGIN IMMEDIATE`, `4800020`–`4800021`), `events` (`4800019` PG capacity re-sync, multi-candidate `inbox.Candidates()` avoiding head-of-line blocking, uncanceled outbox `Complete`, NATS `Term()`/`Close()`), and `modules/realtime` (stop ingress before `Quiesce`/`Drain`, deferred `admit` release, uncanceled `DeleteConsumer`).
- **Pre-`v0.5.0` Platform SaaS, Webhook, ShareLink & CLI Scaffold (`platform/{cache,lock,ratelimit,features,settings,i18n,blob}`, `modules/{webhook,sharelink}`, `internal/scaffold`, migrations `4800026`, `4800031`–`4800035`)**:
  - Hardened `platform/{cache,lock,ratelimit}` (Redis Lua/memory atomicity, fencing tokens, login throttle bounds), `platform/features` (`4800032`), `platform/settings` (`4800026`), `platform/i18n` (strict BCP-47 & IANA timezone validation rejecting host `Local`, `4800031`), and `platform/blob` (`4800033` + local/S3 confinement).
  - Hardened `modules/webhook` (full `(tenant_id, scope_kind, scope_id)` subscription & delivery isolation, leased delivery claiming, SSRF target validation, `4800034`), `modules/sharelink` (UOW participation, strict atomic redemption & MySQL `utf8mb4_bin` `4800035`), and `internal/scaffold` (multi-database PostgreSQL/MySQL/SQLite support in `pangolin migrate status` and `doctor --live` via `UC-CLI-05`, pre-backup symlink/file rejection, atomic rename rollback tracking, manifest/cycle/profile validation).

### Changed

- **Raised 7-Dimension Testing & Acceptance Standard (`tests/quality/standard.json`, `scripts/test_quality_gate.py`, `scripts/test_runner.py`, `scripts/local_ci.py`)**:
  - Raised raw statement coverage gate from ≥ 90% (12 prefixes) to **≥ 92.00% overall** AND **≥ 90.00% on every handwritten framework production package** across all 12 framework subsystem prefixes, plus mandatory testing of all 4 optional sub-modules (`persistence/bob`, `modules/identity/oidc`, `platform/blob/s3`, `platform/cache/redis`).
  - Enforced all 7 test-type dimensions (`T1`–`T7`) in CI: 22 Go native `Fuzz*` targets, adversarial security negative suites, barrier-synchronized concurrency/`-race`/fault suites, real 3-DB `./tests/portability` integration & `-race` execution, ArchGuard + standalone Go doc-example compilation, and 11 `Benchmark*` smoke suites.

## [0.5.0] - 2026-12-05

Fifth minor release of **panGOlin Framework** (`github.com/pangolin-framework/pangolin`), delivering business document modules, workflow/saga engines, multi-service evolution primitives, and AI module-contract guardrails with zero new third-party dependencies in root `go.mod`: declarative state machine with 3-DB transition history, two-layer atomic sequences & mixed-radix odometer serial numbers with `OverflowTiers`, FK-free object tags & object versioning with isolated ShareLink/Blob bridge packages, DB-backed workflow engine & event-driven Process Manager Saga, signed cross-service context propagation, service-namespaced dynamic definitions, hybrid per-tenant database routing, `domain.ExtraProperties`, and `archguard` module-contract enforcement.
See [docs/release-notes/0.5.0.md](docs/release-notes/0.5.0.md) for the full release notes and [docs/evidence/v0.5.0.md](docs/evidence/v0.5.0.md) for verification evidence.

### Added

- **Declarative State Machine & 3-DB History** (`platform/statemachine`, `platform/statemachine/database`, migration `4800001_statemachine_history.sql`):
  - Generic zero-dependency `Definition[E, S, T]`, `Builder`, and `Runner` with startup graph validation, `UnreachableStates()`, Mermaid `stateDiagram-v2` export, strict writable UOW + tenant ownership boundaries, sync/async guards, `RequirePermission`, `CanFire`/`PermittedTriggers`, same-transaction `StateChangedEvent`, and 3-DB transition history.
- **Atomic 3-DB Sequences & Mixed-Radix Odometer Serial Numbers** (`platform/sequence`, `modules/serialnumber`, `modules/serialnumber/http`, migration `4800002_sequence.sql`):
  - Atomic 3-DB sequence counters with rollback reclamation and static `CodeGenerator` (`M-{yyyy}-{seq:4}`, tenant-timezone period rollover, `OverflowWiden`/`OverflowReject`).
  - Tenant-configurable mixed-radix odometer dispenser stored in flattened `platform/settings` (zero new tables) with multi-tier `OverflowTiers` + static pairwise disjointness proof, `StructureHash`/`TierEpoch` live tail-append without counter cutover, `CapacityWarningEvent`, and management HTTP API.
- **Object Tags & ShareLink Bridge** (`modules/objecttags`, `modules/objecttags/{database,http,sharelink}`, migration `4800003_objecttags.sql`):
  - FK-free two-table polymorphic tagging decoupling tag permissions from resource visibility (`DataAccessScope`), N+1-free batch reads, forward filtering/reverse lookup, orphan cleanup, and isolated `modules/objecttags/sharelink` `CrossBoundaryAccessScope` bridge.
- **Object Versioning & Blob Overwrite Bridge** (`modules/objectversioning`, `modules/objectversioning/{database,http,blob}`, `platform/blob`, migration `4800004_objectversioning.sql`):
  - Explicit-action (`Commit`/`Publish`/`Restore`) linear snapshots with `CollectionKey` canonical JSON + SHA-256 deduplication, RFC 6902 key-aligned `Diff`, generic `Reconcile[T, K]`, labels, case pins, `GetAsOf`, protected `Prune`, optional `platform/blob.OverwritePolicy`, and isolated `modules/objectversioning/blob` bridge.
- **DB-Backed Workflow Engine & Event-Driven Saga** (`modules/workflow`, `modules/processmanager`, migrations `4800005_workflow.sql` & `4800006_processmanager.sql`):
  - Neutral workflow contracts + pure-Go DB-backed `Engine` (`Step`, `Branch`, `WaitForEvent`, `WaitUntil`, `StepBack`, `Compensate`, `lock.Locker` + optimistic versioning, inactive-tenant deferral).
  - Event-driven `processmanager` Saga (`HandleInboxEvent`, effectively-once `timeout_token` via `TimeoutJobDefinition`, and reverse compensation).
- **Multi-Service Evolution, Per-Tenant DB Routing & Entity Extensions** (`transport/http/propagation`, `platform/definitions`, `persistence/tenantdb`, `persistence/uow`, `domain`, migrations `4800007_dynamic_definitions.sql` & `4800008_tenant_databases.sql`):
  - `security/keyring`-signed (`HS256`/`EdDSA`) `X-Pangolin-Context` propagation (`RoundTripper` + `Middleware`) restoring `identity` (including `Actor`), `scope`, `i18n`, and `observability`.
  - Service-namespaced dynamic definition sync (`platform/definitions`), backward-compatible `uow.ResourceResolver` + hybrid `persistence/tenantdb` router (envelope-encrypted DSNs, bounded LRU/`IdleTTL` `PoolCache`, deduplicated `MigrateAll`/`SeedAll`), and zero-dependency `domain.ExtraProperties` / `ExtensionManager`.
- **AI Module-Contract Guardrails & Scaffold Hardening** (`tools/archguard`, `internal/scaffold`):
  - Added `MODULE_BRIDGE_ISOLATION` and opt-in `Config.EnforceModuleContracts` (`MODULE_CONTRACT_MISSING`, `MODULE_UNREGISTERED`, `MODULE_PRIVATE_IMPORT`, `MODULE_PRIVATE_PORT_EXPORT`).
  - `pangolin new` now bundles `framework/tools/archguard` and generates a pre-wired `archguard_test.go`, Rule 0 `AGENTS.md`, and `.github/copilot-instructions.md`.

## [0.4.0] - 2026-12-04

Fourth minor release of **panGOlin Framework** (`github.com/pangolin-framework/pangolin`), delivering distributed infrastructure adapters and SaaS operational modules: Typed/Batch/Ephemeral cache + isolated Redis Lua sub-module, distributed locks, multi-dimensional rate limiting & atomic login brute-force throttling, runtime i18n & tenant timezones, Editions/Plans management, Blob containers (Local + isolated S3 sub-module) with quota & orphan GC, audit SHA-256 hash-chain & verify-before-delete archival, pure-stdlib 5-field Cron scheduler, outgoing Webhooks with SSRF protection, and Share Links.
See [docs/release-notes/0.4.0.md](docs/release-notes/0.4.0.md) for the full release notes and [docs/evidence/v0.4.0.md](docs/evidence/v0.4.0.md) for verification evidence.

### Added

- **Cache Extensions, Ephemeral State & Isolated Redis Sub-Module** (`platform/cache`, `platform/cache/redis`):
  - Added `Store` port, generic `Typed[T]`, explicit `HostResource` key space, batch `GetMany`/`SetMany`, and `EphemeralStore` (`SetNX`, `GetAndDelete`, `CompareAndSwap`, `IncrementWindow`) for multi-instance auth challenges, device registrations, and counters.
  - Added isolated Go sub-module `platform/cache/redis` (`github.com/redis/go-redis/v9`) implementing `Cache` (with singleflight stampede protection + write fencing), `EphemeralStore`, `Locker`, `RateLimitStore`, and `LoginThrottleStore` via atomic Redis Lua scripts with Redis Cluster `{hash-tag}` slot co-location.
- **Distributed Locks** (`platform/lock`, `platform/lock/postgres`, `platform/cache/redis`):
  - Neutral `Locker`/`Lease` port with strictly monotonic cross-instance `FencingToken`, lease renewal (`Renew`), and `WithLock` helper across Memory, PostgreSQL session advisory locks (`platform/lock/postgres`), and Redis Lua (`platform/cache/redis`).
- **Multi-Dimensional Rate Limiting & Login Brute-Force Throttling** (`platform/ratelimit`, `platform/cache/redis`):
  - Fixed Window, Sliding Window, Token Bucket, and tenant-timezone CalendarDay/CalendarMonth (DST-aware) algorithms with layered Global/Edition/Tenant/Organization/User/IP rules, standard HTTP rate-limit header middleware, and configurable `FailClosed`/`FailOpen` failure modes.
  - Three-dimensional atomic pre-deduction `LoginThrottler` (`(account, source)`, `source`, `account`) with familiar-source exemption, backed by Memory or a single atomic Redis Lua script.
- **Runtime i18n & Tenant Timezones** (`platform/i18n`, `platform/i18n/database`, `tools/archguard`, migration `4700001_i18n.sql`):
  - Built on `kernel/vfs` with per-module Localization Resources, virtual-path overlay merge, resource inheritance, BCP-47 `Accept-Language` negotiation (`golang.org/x/text/language`), tenant IANA timezone storage (`time/tzdata`), cross-3-DB dynamic overrides, and `archguard` `I18N_KEY_MISSING` static scanning.
- **Editions & Plans Management** (`platform/features`, `platform/features/database`, `platform/features/http`, migration `4700002_editions.sql`):
  - Extended `platform/features` with Feature Groups, Toggle/Numeric/Selection value types, validators, `Default < Edition < Tenant` three-layer resolution, `RequireFeature` HTTP guard, cross-3-DB Editions store, and management HTTP API.
- **Blob Containers, Quotas & Orphan GC** (`platform/blob`, `platform/blob/local`, `platform/blob/database`, `platform/blob/s3`, migration `4700003_blob.sql`):
  - Typed Blob Containers with per-container provider binding, default fallback container, two-phase `pending` → `ready` writes, background orphan GC, edition-backed quota enforcement, path-traversal-safe atomic `platform/blob/local`, and isolated `platform/blob/s3` sub-module (`aws-sdk-go-v2/service/s3`).
- **Audit Hash-Chain / Archival & Pure-Stdlib 5-Field Cron** (`platform/audit`, `platform/audit/http`, `platform/jobs`, `platform/jobs/database`, migrations `4700004_audit_chain.sql` & `4700005_jobs_cron.sql`):
  - Opt-in SHA-256 Hash-Chain tamper-evident audit ledger (`VerifyChain`), verify-before-delete `ArchiveBefore` (write JSONL archive + read-back digest verification + atomic delete with chained boundary event), paginated Query/JSONL/CSV Export, self-audit deduplication, and `platform/audit/http`.
  - Pure-stdlib 5-field Cron parser & scheduler (no `robfig/cron`) with timezone/DST handling, configurable Misfire policies, multi-instance leader dedup, and per-tenant fault-isolated schedule expansion.
- **Outgoing Webhooks & Share Links Modules** (`modules/webhook`, `modules/sharelink`, migrations `4700006_webhook.sql` & `4700007_sharelink.sql`):
  - `modules/webhook`: event registry, tenant subscriptions, `KeyRing` envelope encryption with dual-secret overlap rotation, Standard Webhooks signing & verification helpers, DNS-level SSRF protection, exponential backoff retries, circuit breaker auto-disable, and management HTTP API.
  - `modules/sharelink`: SHA-256 hashed resource share codes scoped by `(resource_type, resource_id, allowed_actions)` with optional anonymous access, expiry, max-use limits, instant revocation, and management HTTP API.

## [0.3.0] - 2026-12-04

Third minor release of **panGOlin Framework** (`github.com/pangolin-framework/pangolin`), delivering ready-to-use authentication for users, devices, and systems, persistent KeyRing & envelope encryption, permissions & encrypted/locked settings management, HTTP hardening, single-tenant preset, API versioning, and 18 `v0.2.0` audit defect remediations.
See [docs/release-notes/0.3.0.md](docs/release-notes/0.3.0.md) for the full release notes and [docs/evidence/v0.3.0.md](docs/evidence/v0.3.0.md) for verification evidence.

### Added

- **Persistent KeyRing & Envelope Encryption** (`security/keyring`, `security/keyring/database`, migration `4200001_keyring.sql`):
  - Pure-stdlib `KeyRing` / `Manager` supporting `AES-256-GCM`, `HS256`, `EdDSA` (Ed25519), `ES256`, `RS256`, redacted `SecretBytes`/`Key`, atomic race-free DB auto-initialization (`WithAutoInit`), rotation, revocation, and `AESGCMEncryptor` (`pgk1:...`) across PostgreSQL, MySQL 8.4, and SQLite.
- **HTTP Hardening, Single-Tenant Preset & API Versioning** (`transport/http`, `tenancy`, `cmd/pangolin`):
  - Trusted proxy `ClientResolver` (CIDR-validated right-to-left `X-Forwarded-For` peeling into ambient `ClientInfo`), `SecurityHeaders` (`Default` & `Admin` `Cache-Control: no-store`), `SPAHandler` over `io/fs.FS` / `*kernel/vfs.Overlay`.
  - `tenancy.NewSingleTenant` & `transport/http.WithSingleTenant` host-only preset preserving the multi-tenant DB schema for smooth upgrades.
  - `transport/http.VersionedRouter` with RFC 9745 `Deprecation` / RFC 8594 `Sunset` / `Link` headers plus live-route-backed `OpenAPIHandler` and `WriteOpenAPIFiles`.
- **Permissions & Settings Completion** (`security/policy/{database,http}`, `platform/settings/{database,http}`, `tools/archguard`):
  - ABP-style `policy.Registry` (`PermissionGroup`, `PermissionDefinition`, parent-child hierarchy, `AllowedScopeKinds`), cross-3-DB `GrantStore` (`4300001_permissions.sql`) for custom roles & multi-provider grants, HTTP management API, and `archguard.Config.DefinedPermissions` (`PERMISSION_UNDEFINED`).
  - Cross-3-DB `settings/database.Store` (`4300002_settings.sql`), AES-256-GCM encrypted settings (`WithEncryptor`, redacted on `Inspect`), config lock (`WithLockedConfiguration` / `ErrLocked`), full resolution `Chain` inspection, list item validation & pre-delete protection hooks, cross-node `HandleChange`/`Reload`, and management HTTP API.
- **Account, TOTP, Impersonation & External OIDC Modules** (`security/authn`, `security/identity`, `modules/identity`, `modules/identity/oidc`):
  - Pure-stdlib `authn.KeyRingJWT` (`HS256`/`EdDSA`/`ES256`/`RS256`) with per-request `AccountChecker` for instant suspension; `identity.Impersonator` (`Actor` + `Subject` with mandatory audit, forbidding self/chained impersonation).
  - `modules/identity` (`4400001_identity.sql`) with Argon2id (`golang.org/x/crypto/argon2`), per-tenant/global uniqueness, stateful browser sessions, opaque refresh token rotation with replay family revocation, signup approval queue (`pending` → `approve`/`reject`), password-change revocation of other sessions, RFC 6238 TOTP + recovery codes, security events, and `/auth`, `/me`, `/admin` HTTP endpoints.
  - Isolated Go sub-module `modules/identity/oidc` (`4400002_identity_oidc.sql`) using `golang.org/x/oauth2` + `github.com/coreos/go-oidc/v3` for Auth-Code + PKCE, dynamic KeyRing-encrypted providers, unbound `create`/`bind` flows, and group-to-role sync.
- **API Key & Device Key Login Modules** (`modules/apikey`, `modules/deviceauth`):
  - Pure-stdlib `modules/apikey` (`4500001_apikey.sql`) with creator permission ceiling (`ErrPermissionEscalation`), zero-downtime rotation, instant revocation with realtime disconnect hook (`OnRevoked`), and expiration reminders.
  - Pure-stdlib Ed25519 `modules/deviceauth` (`4600001_deviceauth.sql`) with browser approval URL/fingerprint/confirm code, Challenge-Response `identity.Verifier`, signed management HTTP requests (`Method + URI + Body + Timestamp + Nonce` with replay window), key rotation, and instant revocation.

### Fixed

- Remediated audit items `PGL-001`..`PGL-018` ($O(1)$ `queue_counters` capacity migrations, `domain.ErrVersionOverflow`, `tools/archguard` semantic hardening, UOW `Begin` leak/typed-nil fix, `persistence/datafilter` strict typing + `RegisterProtected`, SQLite `busy_timeout(5000)` + `WAL`, `kernel/vfs` typed-nil guard, core benchmarks, and test race fixes).

## [0.2.0] - 2026-12-02

Second minor release of **panGOlin Framework** (`github.com/pangolin-framework/pangolin`), delivering Entity-First configuration-driven three-database portability, platform foundations, AI engineering guardrails, SignalR realtime integration, and tri-locale versioned documentation.
See [docs/release-notes/0.2.0.md](docs/release-notes/0.2.0.md) for the full release notes and [docs/evidence/v0.2.0.md](docs/evidence/v0.2.0.md) for verification evidence.

### Added

- **Entity-First & Full-Platform 3-Database Neutralization** (`domain`, `persistence/datafilter`, `persistence/database`, `persistence/migration`, `tenancy/database`, `platform/audit`, `persistence/idempotency`, `events/database`, `platform/jobs/database`, `modules/organization`):
  - Zero-dependency `domain` capability interfaces & standard mixins (`Audited`, `SoftDeletable`, `Versioned`, `Validatable`).
  - Type-safe generic `persistence/datafilter` built on immutable `kernel/ambient` chains with fail-closed `ErrProtectedFilter` protection for Tenant/Scope isolation.
  - Dialect-neutral `database.EntityMeta[T]`, `WhereBuilder`, `DialectFromConfig`, `Dialect.Table`, `InsertIgnoreSQL`, `TimestampParam`/`ParseTimestamp`/`ParseBool`, and cross-engine `IsUniqueViolation`.
  - All 7 platform infrastructure modules neutralized across **PostgreSQL 18.7, MySQL 8.4, and SQLite** with zero code changes when switching `database.driver` (retaining full backward compatibility with v0.1.0 PostgreSQL-specific packages).
- **Optional `persistence/bob` Sub-Module** (`persistence/bob`):
  - Isolated Go sub-module bridging `stephenafamo/bob` `QueryMod` composition with `persistence/uow`, `database.Executor`, `persistence/datafilter`, and SQLite ReadOnly write-intent guards.
- **Platform Foundations** (`kernel/vfs`, `kernel/config`, `persistence/seed`, `cmd/pangolin`):
  - Zero-dependency `io/fs.FS` module resource overlay (`kernel/vfs`) ordered by the Module DAG with `OpenAll` multi-layer merge and dev `os.DirFS` override support.
  - `kernel/config` `EnvSource` naming styles (`.NET` camelCase + `__` case-insensitive, `UPPER_SNAKE`, double-underscore) with strict collision rejection.
  - Module-DAG-ordered, multi-tenant, soft-delete-aware Entity-First data seeding (`persistence/seed` `EnsureEntities[T, K]`) integrated with `pangolin seed`.
- **AI Engineering Guardrails & Documentation Quality** (`tools/archguard`, `docs/guides/anti-patterns.md`, `scripts/check_docs_imports.py`):
  - Static AST architecture guard (`tools/archguard`) checking Domain/Application boundaries, raw DB/Tx UOW bypass, soft-delete query escapes, and dialect SQL in seeders, plus explicit documented escape hatches.
  - Anti-patterns defense guide, `AGENTS.md` bundled in `pangolin new` scaffolds, and automated Go import verification across Markdown docs.
- **Tri-Locale Versioned Documentation** (`docs/site`):
  - Full `zh-Hant` / `en` / `ja-JP` localization (53 docs × 3 locales), frozen `0.1.0` historical snapshot, `@docusaurus/faster` build acceleration, and local preview CORS / reverse-proxy-safe redirects.

## [0.1.0] - 2026-11-27

Initial v0.1.0 release of **panGOlin Framework** (`github.com/pangolin-framework/pangolin`).
See [docs/release-notes/0.1.0.md](docs/release-notes/0.1.0.md) for the full release notes, compatibility boundaries, and verification evidence, and visit the [official documentation site](https://pangolin-framework.github.io/pangolin/).

### Added

- **Kernel, Module DAG & Visibility DI** (`kernel/ambient`, `kernel/module`, `kernel/di`, `kernel/config`, `kernel/runtime`, `kernel/app`):
  - Compile-time typed module graph (`module.Of[T]()`), deterministic topological planning, three-phase configuration, sealed visibility-enforced DI container (`AddSingleton` / `AddTransient` / `AddOperation`, `Export`, explicit `Replace`), layered configuration (`defaults < file < environment < cli`), and graceful Quiesce/Drain shutdown.
  - Immutable Copy-on-Write `kernel/ambient` (`ambient.Var[T]`) context propagation with zero global mutable state.
- **Unit of Work & Neutral Persistence** (`persistence/uow`, `persistence/database`, `persistence/postgres`, `persistence/mysql`, `persistence/sqlite`, `persistence/migration`, `persistence/idempotency`):
  - Strict `UnitOfWorkManager.Within` contract (`Required` / `RequiresNew` / `Detach`, `ReadOnly` / `ReadWrite`, completion hooks, `UOW_COMMIT_UNKNOWN`), PostgreSQL pgx adapter, neutral `persistence/database` port with MySQL and pure-Go SQLite adapters, Goose deployment migrations with global advisory locking, and command idempotency.
- **Application & HTTP Transport** (`application`, `transport/http`, `kernel/errors`):
  - Declarative `application.Runner`, `CommandResult` / `QueryResult` / `AuthorizedCommand`, typed HTTP endpoints (`CommandEndpoint` / `QueryEndpoint`), short-scope `StreamOperation`, and RFC 9457 Problem Details mapping.
- **Security, Multi-Tenancy & Optional Organization Module** (`security/*`, `tenancy`, `modules/organization`):
  - Extensible `identity.Verifier` / `Pipeline`, RS256 JWT/JWKS authentication, fail-closed tenant & neutral resource scope isolation, PostgreSQL `FORCE RLS`, deny-by-default authorization with explicit user deny precedence, and optional `modules/organization` (Enterprise / Organization / Membership governance and `resource_scopes` catalog).
- **Reliable Events, Background Jobs & Optional Realtime** (`events/*`, `platform/jobs`, `modules/realtime`):
  - Local FIFO events, versioned Integration Event envelopes, bounded PostgreSQL Outbox/Inbox with lease fencing and NATS JetStream delivery, persistent background jobs with bounded retry and dead-letter replay, and optional SignalR realtime module (`modules/realtime`).
- **Platform Services & Observability** (`platform/audit`, `platform/settings`, `platform/features`, `platform/cache`, `observability`):
  - Transactional required audit and independent security logs, 5–7 layer hierarchical Settings, permission-bounded Features, scoped Memory Cache, and explicit OpenTelemetry tracing/metrics/JSON logs with `/livez` and `/readyz` probes.
- **CLI & Samples** (`cmd/pangolin`, `examples/basics`, `examples/moduleapp`, `examples/bookstore`, `examples/realtime`):
  - `pangolin` CLI supporting `new` (`tenant-only` / `--with organization` / `--realtime`), `module add --preset service`, `migrate create` / `status`, `doctor [--live]`, `generate openapi`, and three-way safe `upgrade` workflow.
- **Versioned Documentation Site** (`docs/site`):
  - Docusaurus documentation website with local zh/en search, runnable example snippets, and GitHub Pages automated deployment.
