# Changelog

All notable changes to **panGOlin Framework** will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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
