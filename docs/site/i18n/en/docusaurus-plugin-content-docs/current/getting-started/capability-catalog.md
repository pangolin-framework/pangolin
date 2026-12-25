---
title: Capability & Package Catalog
description: Four high-frequency decision matrices and the complete nine-domain package catalog for panGOlin Framework, covering Go import paths, packaging, migrations, and scope isolation behavior.
---

# Capability & Package Catalog

This page is the single authoritative package selection guide for engineers and AI agents building on panGOlin Framework.

## Four High-Frequency Decision Matrices

### 1. Data Access

| Need | Recommended Option | Notes |
|---|---|---|
| Zero-extra-dependency portability across PostgreSQL / MySQL / SQLite | `github.com/pangolin-framework/pangolin/persistence/database` (`EntityMeta[T]`, `CurrentWithScope`) | Native UOW, `datafilter`, and dialect placeholder support |
| Strongly typed SQL QueryMod and complex joins | `github.com/pangolin-framework/pangolin/persistence/bob` | Separate Go sub-module (`go get`) with `ContextualMods` |
| Ent schema-driven application | `github.com/pangolin-framework/pangolin/persistence/ent` | Separate Go sub-module paired with `uow` |
| Portable migrations and PostgreSQL RLS dual-mode | `github.com/pangolin-framework/pangolin/persistence/migration` | Supports `WithPostgresRLS(false)` and `reconcile-rls` |

### 2. Authentication

| Client / Actor | Recommended Package | Notes |
|---|---|---|
| Humans (passwords, sessions, JWT, 2FA) | `github.com/pangolin-framework/pangolin/modules/identity` | Argon2id, short-lived JWT, refresh replay guard, TOTP |
| Headless devices / CLI public-key challenge-response | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | Pure stdlib Ed25519; replaces deprecated `modules/deviceauth` |
| Service-to-service / delegated scripts | `github.com/pangolin-framework/pangolin/modules/apikey` | Creator-bound permission ceiling & `ScopePolicy` (`exact`/`subtree`/`allowlist`) |
| Self-hosted multi-tenant IdP / MCP protection | `github.com/pangolin-framework/pangolin/modules/oidcserver` | Built-in OIDC authorization server |

### 3. HTTP & Frontend Delivery

| Pattern | Recommended Option | Notes |
|---|---|---|
| JSON APIs & multi-location versioning | `github.com/pangolin-framework/pangolin/transport/http` (`Endpoints`, `NewVersionedRouterWithConfig`) | `Path`/`Query`/`Header` single or combined modes, deduplicated OpenAPI 3.1 |
| Embedded SPA & cross-origin controls | `transport/http` (`NewSPAHandler`, `NewCORSMiddleware`) | Fail-closed origin allowlist; forbids wildcard with `AllowCredentials` |
| Server-rendered HTML & anti-CSRF forms | `transport/http/mvc`, `transport/http/pages`, `transport/http/views`, `NewCSRFProtector` | Session-bound HMAC backed by `security/keyring` |
| One-way streaming vs bidirectional Hub | `SSEEndpoint` vs `github.com/pangolin-framework/pangolin/modules/realtime` | SSE requires no broker; SignalR Hub integrates NATS JetStream |

### 4. State, Workflows & Coordination

| Use Case | Recommended Package | Notes |
|---|---|---|
| Single aggregate lifecycle transitions | `github.com/pangolin-framework/pangolin/platform/statemachine` | Lightweight state guard |
| Durable multi-step event waits & SLAs | `github.com/pangolin-framework/pangolin/modules/workflow` | Persisted long-running workflows |
| Cross-service event-driven sagas | `github.com/pangolin-framework/pangolin/modules/processmanager` | Asynchronous compensation coordination |

---

## Complete Nine-Domain Package Catalog

| Domain | Go Import Path | Packaging | `MigrationsFor` | Scope Behavior |
|---|---|---|---|---|
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/ambient` | Core | No | Immutable context chain |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/app` | Core | No | Host runner & `WithUID` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/clock` | Core | No | Built-in DI Singleton |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config` | Core | No | Layered config & `EnvSource` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/di` | Core | No | Explicit visibility DI |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/module` | Core | No | Compile-time DAG |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/options` | Core | No | Typed module options |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/runtime` | Core | No | `StartRoot` & graceful drain |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/uid` | Core | No | Optional DI UUIDv7/v4 & Fake |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/vfs` | Core | No | Module resource overlays |
| **Domain / App** | `github.com/pangolin-framework/pangolin/domain` | Core | No | Stdlib-only mixins |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application` | Core | No | `Runner` & tx policies |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/uow` | Core | No | `Required`/`RequiresNew`, blocks anonymous writes |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/database` | Core | No | Dialect-neutral & `RLSMode` |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/datafilter` | Core | No | Mandatory owner & soft-delete predicates |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/postgres` | Core | No | Dual-mode `enforced` / `app_only` |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/mysql` | Core | No | App-layer enforced isolation |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/sqlite` | Core | No | Pure Go, serialized writer |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/migration` | Core | Yes (`ScopeMigrationsFor`) | Goose filter & `ReconcilePostgresRLS` |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/idempotency` | Core | Yes | Exact-owner idempotency keys |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/seed` | Core | No | Dialect-neutral idempotent seeding |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/tenantdb` | Core | Yes | Per-tenant dedicated DB routing |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/identity` | Core | No | Auth pipeline, `KeyScopeConstraint`, anonymous reads |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/authn` | Core | No | JWT validator |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/keyring` | Core | Yes (`database` subpackage) | Key rotation & revocation |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope` | Core | No | Custom/parallel DAG hierarchy SPI |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/policy` | Core | Yes (`database` subpackage) | `GrantAuthorizer`, inheritance, deny-wins |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/tenancy` | Core | Yes (`database` subpackage) | Tenant resolution & single-tenant defaults |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/distributed` | Core | No | Versioned `Envelope` |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/local` | Core | No | In-process transactional events |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/outbox` | Core | No | Reliable Outbox publisher |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/inbox` | Core | No | Idempotent Inbox consumer |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/database` | Core | Yes | Three-DB Outbox / Inbox |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/nats` | Core | No | NATS JetStream adapter |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/modules/realtime` | Optional | No | SignalR realtime hub |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http` | Core | No | CORS, CSRF, multi-location versioning, SSE, streaming |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation` | Core | No | Signed downstream propagation |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange` | Core | No | RFC 8693 OAuth token exchange |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/platform/httpclient` | Core | No | Dial-time SSRF guard, breaker, idempotent retries |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/audit` | Core | Yes | Required audit & hash chain |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/settings` | Core | Yes (`database` subpackage) | Dynamic N-layer scope settings |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/features` | Core | Yes (`database` subpackage) | Editions & ceiling intersections |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache` | Core | No | Memory cache |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/lock` | Core | No | Distributed locks & fencing tokens |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/ratelimit` | Core | No | `DimensionScope` & parent aggregate cap |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/i18n` | Core | Yes (`database` subpackage) | Localization & tenant timezones |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob` | Core | Yes (`database` subpackage) | Blob storage & orphan GC |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/definitions` | Core | Yes (`database` subpackage) | Dynamic definitions |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs` | Core | Yes (`database` subpackage) | 5-field cron & background jobs |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/sequence` | Core | Yes | Sequence counters |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/organization` | Optional | Yes | Enterprise / organization governance |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/webhook` | Optional | Yes | Outbound webhooks + SSRF guard |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/sharelink` | Optional | Yes | Expiring share links |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objecttags` | Optional | Yes | Polymorphic tags (`string` `object_id`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectversioning` | Optional | Yes | Polymorphic version snapshots |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow` | Optional | Yes | Durable workflow engine |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/processmanager` | Optional | Yes | Event-driven saga manager |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai` | Optional | No | AI model contracts |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aitools` | Optional | No | Policy-gated tool calls |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiagent` | Optional | No | Agent runtime |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiworkspace` | Optional | Yes | Dynamic scope-ancestry policy resolution |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/mcp` | Sub-module | No | Separate `go get`; `ScopeModeMultiScope` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/pangolintest` | Core | No | Public integration test harness (SQLite/Goose) |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/archguard` | Core | No | Static guardrails & AI iron cage |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/observability` | Core | No | OpenTelemetry & `TraceParent` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/cmd/pangolin` | CLI | No | `new`, `module add --preset crud`, `check`, `migrate reconcile-rls` |
