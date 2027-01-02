---
title: Capability & Package Catalog
sidebar_label: Capability Catalog
description: Five high-frequency decision matrices and the complete nine-domain package catalog for panGOlin Framework, covering Go import paths, packaging, migrations, and scope isolation behavior.
---

# Capability & Package Catalog

This page is the single authoritative package selection guide for engineers and AI agents building on panGOlin Framework.

## Five High-Frequency Decision Matrices

### 1. Data Access

| Need | Recommended Option | Notes |
|---|---|---|
| Zero-extra-dependency portability across PostgreSQL / MySQL / SQLite | `github.com/pangolin-framework/pangolin/persistence/database` (`EntityMeta[T]`, `CurrentWithScope`, `After` keyset paging) | Native UOW, `datafilter`, and dialect placeholder support |
| Strongly typed SQL QueryMod and complex joins | `github.com/pangolin-framework/pangolin/persistence/bob` | Separate Go sub-module (`go get`) with `ContextualMods` |
| Ent schema-driven application | `github.com/pangolin-framework/pangolin/persistence/ent` | Separate Go sub-module paired with `uow` |
| Portable migrations and PostgreSQL RLS dual-mode | `github.com/pangolin-framework/pangolin/persistence/migration` | Supports `WithPostgresRLS(false)` and `reconcile-rls` |

### 2. Authentication

| Client / Actor | Recommended Package | Notes |
|---|---|---|
| Humans (passwords, sessions, JWT, 2FA) | `github.com/pangolin-framework/pangolin/modules/identity` | Argon2id, short-lived JWT, refresh replay guard, TOTP |
| Headless devices / CLI public-key challenge-response | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | Pure stdlib Ed25519; replaces deprecated `modules/deviceauth` |
| Service-to-service / delegated scripts | `github.com/pangolin-framework/pangolin/modules/apikey` | Creator-bound permission ceiling & `ScopePolicy` (`exact`/`subtree`/`allowlist`) |
| Phishing-resistant Passkeys / AAL3 MFA | `github.com/pangolin-framework/pangolin/modules/identity/webauthn` | 100% pure-stdlib CBOR/COSE (ES256/EdDSA/RS256) & synced `signCount=0` clone guard |
| Enterprise directory sync & instant deprovisioning | `github.com/pangolin-framework/pangolin/modules/scim` | Pure-stdlib RFC 7643/7644, Entra ID/Okta PATCH quirks & atomic revocation |
| Self-hosted multi-tenant IdP / MCP protection | `github.com/pangolin-framework/pangolin/modules/oidcserver` | Built-in OIDC authorization server |

### 3. HTTP & Frontend Delivery

| Pattern | Recommended Option | Notes |
|---|---|---|
| JSON APIs & multi-location versioning | `github.com/pangolin-framework/pangolin/transport/http` (`Endpoints`, `TypedQueryEndpoint`, `DecodeQuery`, `NewVersionedRouterWithConfig`) | `Path`/`Query`/`Header` single or combined modes, automatic OpenAPI 3.1 DTO schemas |
| Embedded SPA & cross-origin controls | `transport/http` (`NewSPAHandler`, `NewCORSMiddleware`) | Fail-closed origin allowlist; forbids wildcard with `AllowCredentials` |
| Server-rendered HTML & anti-CSRF forms | `transport/http/mvc`, `transport/http/pages`, `transport/http/views`, `NewCSRFProtector` | Session-bound HMAC backed by `security/keyring` |
| One-way streaming vs bidirectional Hub | `SSEEndpoint` vs `github.com/pangolin-framework/pangolin/modules/realtime` | SSE requires no broker; SignalR Hub integrates NATS JetStream |

### 4. State, Workflows & Coordination

| Use Case | Recommended Package | Notes |
|---|---|---|
| Single aggregate lifecycle transitions | `github.com/pangolin-framework/pangolin/platform/statemachine` | Lightweight state guard |
| Durable multi-step event waits & SLAs | `github.com/pangolin-framework/pangolin/modules/workflow` | Persisted long-running workflows |
| Cross-service event-driven sagas | `github.com/pangolin-framework/pangolin/modules/processmanager` | Asynchronous compensation coordination |
| Tri-state decisions, static CEL / DMN & stateful rules | `github.com/pangolin-framework/pangolin/modules/decisions` (`cel`, `ai`, `stateful`) | Pure-stdlib zero CGO; 3-DB SQL transpilation & `modules/workflow/cel` bridge |

### 5. Authorization & External Dynamic Authz (4-Tier Ladder)

| Scenario | Recommended Option | Notes |
|---|---|---|
| External system assigns roles/levels (Git / K8s / IAM) | `github.com/pangolin-framework/pangolin/security/scope/external` + `policy.RoleResolver` + `RoleTemplateStore` | Preferred path; prefetches outside UOW with HMAC snapshot and preserves `*policy.GrantAuthorizer` deny-wins (`--preset scope --authority external`) |
| Dynamic attributes / time windows / decision tables | `policy.RuleEvaluator` / `BatchRuleEvaluator` or `github.com/pangolin-framework/pangolin/modules/decisions/policy` | CEL/DMN bridge; `Undetermined` always fails closed |
| Single-row ownership / workflow state | `policy.ResourcePolicy` | Dual permissions `*.update` / `*.update.any`; reads UOW state only |
| Outbound OAuth2 (no `id_token`) & machine credentials | `github.com/pangolin-framework/pangolin/modules/externalcred` | Pure-stdlib S256 PKCE, `keyring.PurposeExternalCred` & lock-serialized refresh |
| Legacy protocol unmappable to `policy.Registry` (last resort) | `external.ProviderConfig.CustomAuthorizeEscapeHatch` | Requires `CustomAuthorizeReason`; still enforces `CheckDelegation` & `Restrictions` |

---

## Complete Nine-Domain Package Catalog

| Domain | Go Import Path | Packaging | `MigrationsFor` | Scope Behavior |
|---|---|---|---|---|
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/ambient` | Core | No | Immutable context chain |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/app` | Core | No | Host runner, `WithUID` & `WithCache` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/cache` | Core | No | Unified cache port, min-heap & request memo |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/clock` | Core | No | Built-in DI Singleton |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config` | Core | No | Layered config, reorderable `Builder`, `EnvSource` & multi-source `SecretStore` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/config/oskeyring` | Core | No | Pure-Go zero-CGO OS credential manager `SecretStore` |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/di` | Core | No | Explicit visibility DI |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/module` | Core | No | Compile-time DAG |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/options` | Core | No | Typed module options |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/runtime` | Core | No | `StartRoot` & graceful drain |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/uid` | Core | No | Optional DI UUIDv7/v4 & Fake |
| **Kernel** | `github.com/pangolin-framework/pangolin/kernel/vfs` | Core | No | Module resource overlays |
| **Domain / App** | `github.com/pangolin-framework/pangolin/domain` | Core | No | Stdlib-only mixins |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application` | Core | No | `Runner` & tx policies |
| **Domain / App** | `github.com/pangolin-framework/pangolin/application/paging` | Core | No | Pure-stdlib paging contract, bound cursors & explicit zero-reflection DTO mapping |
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
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/scopecatalog` | Core | Yes (PG additive `4960001`) | Open `resource_scopes` catalog helper |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/bob` | Sub-module | No | Separate `go get` (typed QueryMod + UOW/filter bridge) |
| **Persistence** | `github.com/pangolin-framework/pangolin/persistence/ent` | Sub-module | No | Separate `go get` (Ent SQL driver + UOW bridge) |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/identity` | Core | No | Auth pipeline, `KeyScopeConstraint`, anonymous reads |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/authn` | Core | No | JWT validator |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/keyring` | Core | Yes (`database` subpackage) | Key rotation & revocation |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/pii` | Core | No | AES-256-GCM fields, HMAC blind indexes, audited unmask |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope` | Core | No | Custom/parallel DAG hierarchy SPI |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope/hierarchy` | Core | Yes (`4960003`) | Declarative multi-parent/parallel scope hierarchies |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/scope/external` | Core | No (optional `RoleTemplateStore` `4980001`) | Mode C external authority, zero DB tx coupling, HMAC snapshots |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/security/policy` | Core | Yes (`database` subpackage, incl. `4980001`) | `GrantAuthorizer`, role templates, dynamic SPI, deny-wins |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity` | Optional | Yes (`database` subpackage, `4400001`–`4970006`) | Accounts, Argon2id, sessions, refresh replay guard, TOTP |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity/webauthn` | Optional | Yes (`4970004`) | Pure-stdlib WebAuthn / Passkeys (AAL3 MFA) |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/identity/oidc` | Sub-module | Yes (`4400002`–`4920009`) | Separate `go get` (OIDC client, generation & `LinkID` fences) |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/oidcserver` | Sub-module | Yes (`4940001`) | Separate `go get` (headless OpenID Provider, DCR/MCP) |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/apikey` | Optional | Yes (`database` subpackage, `4500001`–`4930001`) | Dual-mode API keys, ceiling & pagination |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/pubkeyauth` | Optional | Yes (`database` subpackage, `4900001`–`4910003`) | RFC 10027 public-key OOB auth (replaces `deviceauth`) |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/accountimport` | Optional | No | Offline per-row atomic account & credential import |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/scim` | Optional | Yes (`4970005`) | RFC 7643/7644 provisioning (incl. `http` subpackage) |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/modules/externalcred` | Optional | Yes (`database` subpackage, `4980002`–`4980003`) | S256 PKCE OAuth2 without `id_token`, machine tokens & locked refresh |
| **Security & Tenancy** | `github.com/pangolin-framework/pangolin/tenancy` | Core | Yes (`database` subpackage) | Tenant resolution & single-tenant defaults |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/distributed` | Core | No | Versioned `Envelope` |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/local` | Core | No | In-process transactional events |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/outbox` | Core | No | Reliable Outbox publisher |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/inbox` | Core | No | Idempotent Inbox consumer |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/database` | Core | Yes | Three-DB Outbox / Inbox |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/http` | Core | No | DLQ stats/list/replay HTTP control plane (no `modules/*` imports) |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/events/nats` | Core | No | NATS JetStream adapter |
| **Events & Realtime** | `github.com/pangolin-framework/pangolin/modules/realtime` | Optional | No | SignalR realtime hub |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http` | Core | No | CORS, CSRF, multi-location versioning, SSE, streaming |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/mvc` | Core | No | Optional MVC routing & HTML endpoints |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/pages` | Core | No | Optional page-based routing |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/views` | Core | No | Stdlib-only isolated `html/template` engine |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/staticfiles` | Core | No | Stdlib-only static file middleware |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/webassets` | Core | No | Dual-overlay module web resources |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation` | Core | No | Signed downstream propagation |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange` | Core | No | RFC 8693 OAuth token exchange |
| **Transport & Outbound** | `github.com/pangolin-framework/pangolin/platform/httpclient` | Core | No | Dial-time SSRF guard, breaker, idempotent retries |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/audit` | Core | Yes | Required audit & hash chain |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/settings` | Core | Yes (`database` subpackage) | Dynamic N-layer scope settings |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/features` | Core | Yes (`database` subpackage) | Editions & ceiling intersections |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache` | Core | No | Memory cache |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/cache/redis` | Sub-module | No | Separate `go get` (isolates `go-redis/v9` Lua cache/lock/ratelimit) |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/lock` | Core | No | Distributed locks & fencing tokens |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/ratelimit` | Core | No | `DimensionScope` & parent aggregate cap |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/i18n` | Core | Yes (`database` subpackage) | Localization & tenant timezones |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob` | Core | Yes (`database` subpackage) | Blob storage & orphan GC |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/blob/s3` | Sub-module | No | Separate `go get` (isolates `aws-sdk-go-v2/service/s3`) |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/definitions` | Core | Yes (`database` subpackage) | Dynamic definitions |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs` | Core | Yes (`database` subpackage) | 5-field cron & background jobs |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/jobs/http` | Core | No | Jobs & Cron control-plane HTTP (`uow.ReadWrite` audited) |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mail` | Core | No | Neutral message/transport contracts, `TransportFactory`, `NullMailer`, `MemoryMailer` (legacy `SMTPMailer`/`Renderer` deprecated) |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mail/gomail` | Sub-module | No | Separate `go get` (isolates `github.com/wneessen/go-mail`, zero third-party type leakage) |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/mailtemplate` | Core | No | `Subject`/auto-escaped HTML/Text/`standard.layout`, `kernel/vfs` + `platform/i18n`, AST guardrails |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/statemachine` | Core | Yes (`database` subpackage, `4800001`) | Aggregate state machine & transition history |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/tabular` | Core | No | Zero-dep streaming CSV & formula-injection defense |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/tabular/excel` | Sub-module | No | Separate `go get` (isolates `excelize/v2` `.xlsx` streaming) |
| **Platform Services** | `github.com/pangolin-framework/pangolin/platform/sequence` | Core | Yes | Sequence counters |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/organization` | Optional | Yes | Enterprise / organization governance |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/serialnumber` | Optional | No | Mixed-radix odometer serial numbers (reuses `platform/settings`, incl. `http`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/webhook` | Optional | Yes | Outbound webhooks + SSRF guard |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/sharelink` | Optional | Yes | Expiring share links (incl. v2 short-code hash `4960006`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objecttags` | Optional | Yes | Polymorphic tags (`string` `object_id`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectmetadata` | Optional | Yes (`4960004`) | Non-invasive external metadata |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectlocking` | Optional | Yes (`4960005`) | WebDAV-style checkout edit locks (hashed tokens only) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/objectversioning` | Optional | Yes | Polymorphic version snapshots |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/notification` | Optional | Yes (`4960007`) | In-app inbox & mandatory security categories |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/mail` | Optional | Yes (`4990001`) | 12 encrypted/non-user `mail.*` settings, `platform/jobs` queue & `/mail/*` HTTP |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/mailtemplate` | Optional | Yes (`4990002`) | Scoped DB overrides, `kernel/cache` epoch invalidation, CAS + trial render & `/mail-templates/*` HTTP |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/filemanagement` | Optional | Yes (`4960008`) | Virtual directory tree & short-UOW quota reservations |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow` | Optional | Yes | Durable workflow engine & dynamic JSON graphs (`4960009`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/approval` | Optional | Yes (`4960010`) | Approval governance, anti-self-approval, snapshot hash |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/tenantmanagement` | Optional | Yes (`4960011`) | Host-only tenant lifecycle & encrypted DSNs (incl. `http`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/processmanager` | Optional | Yes | Event-driven saga manager |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions` | Optional | Yes (`4970001`) | Tri-state decision core, `MinConfidence` & redacted logs |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/cel` | Optional | Yes (`4970002`) | Pure-stdlib CEL / DMN tables / DAG & SQL transpilation |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/stateful` | Optional | Yes (`4970003`) | Eight stateful temporal rule classes & 2-stage recompute |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/decisions/policy` | Bridge | No | Bridges decisions to `policy.BatchRuleEvaluator` (`RestrictOnly`) |
| **Business Modules** | `github.com/pangolin-framework/pangolin/modules/workflow/cel` | Bridge | No | Dynamic workflow branch CEL bridge |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai` | Optional | No | AI model contracts |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/ai/openai` | Sub-module | No | Separate `go get` (OpenAI Responses API adapter, zero SDK leak) |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aitools` | Optional | No | Policy-gated tool calls |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiagent` | Optional | No | Agent runtime |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/aiworkspace` | Optional | Yes | Dynamic scope-ancestry policy resolution |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/decisions/ai` | Bridge | No | Pinned-model AI decision provider & batched outputs |
| **AI & MCP** | `github.com/pangolin-framework/pangolin/modules/mcp` | Sub-module | No | Separate `go get`; `ScopeModeMultiScope` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/pangolintest` | Core | No | Public integration test harness (SQLite/Goose) |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/archguard` | Core | No | Static guardrails & AI iron cage |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/tools/vogen` | Core | No | Versioned Value Object codec generator (`pangolin vo`) |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/observability` | Core | No | OpenTelemetry & `TraceParent` |
| **Testing & Guardrails** | `github.com/pangolin-framework/pangolin/cmd/pangolin` | CLI | No | `new`, `module add --preset service\|crud\|scope`, `check`, `secrets`, `vo`, `middleware-check`, `migrate reconcile-rls` |
