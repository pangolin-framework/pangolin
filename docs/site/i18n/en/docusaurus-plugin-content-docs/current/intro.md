---
title: panGOlin User Guide
slug: /
description: A modular application framework for Go engineers with explicit DI, strict Unit of Work, fail-closed multi-tenancy, and reliable events.
---

**panGOlin** is a modular application framework for medium-to-large **Go applications**. It lets teams ship a clean **Modular Monolith** today with explicit module boundaries, strict Unit of Work transactions, fail-closed tenant/scope isolation, and reliable Outbox/Inbox events — while keeping the path open to split services later.

If you already know basic Go (structs, interfaces, `context.Context`, error handling) and want to avoid letting a growing codebase devolve into global variables, `*sql.Tx` threaded everywhere, and tangled imports, this manual is for you.

---

## What Problems Does panGOlin Solve?

As Go projects and teams grow without architectural guardrails, the same pain points keep appearing. panGOlin addresses each with explicit, verifiable mechanisms:

| Pain Point as Projects Grow | panGOlin Solution | Where to Start |
|---|---|---|
| Bloated `main.go`, circular module imports, and fragile start/stop order | **Module DAG & Lifecycle**: Declare dependencies at compile time, start in topological order, and shut down cleanly in reverse | [Quickstart](getting-started/quickstart.mdx) → [Modules](fundamentals/modules.md) |
| Services calling `New` directly, hard to test, or hidden global state | **Constructor DI & Visibility Boundaries**: Unexported services stay private; supports Singleton, Transient, and Operation lifetimes | [Dependency Injection](fundamentals/dependency-injection.mdx) |
| Config scattered across environments; missing env vars discovered after startup | **Layered Config & Startup Validation**: `defaults < file < secrets < environment < cli` with fail-fast validation before modules start | [Configuration](fundamentals/configuration.mdx) |
| Threading `*sql.Tx` through services and swallowing child errors into partial commits | **Unit of Work (UOW) & Facades**: `application.CommandResult` / `Within` own transaction lifecycle with `Required` / `RequiresNew` / `Nested` | [Unit of Work](data/unit-of-work.md) |
| Business logic tied to one DB driver, making engine switches or testing costly | **Neutral Data Access Port**: Unify on `persistence/database` with PostgreSQL, MySQL, and SQLite adapters | [Neutral Data Access](data/database.md) |
| Forgotten `WHERE tenant_id = ?` or spoofed tenant headers in multi-tenant SaaS | **Trusted Context + Policy + RLS**: Verify identity, resolve Tenant/Scope, enforce deny-wins permissions, and apply DB RLS | [Authentication](security/authentication.md) → [Multi-Tenancy](security/multi-tenancy.md) |
| Publishing messages after DB commit causing split-brain on rollback | **Local Event + Outbox / Inbox**: Persist events in the business transaction and deliver reliably with deduplication | [Event Format](events/integration-events.mdx) → [Reliable Delivery](events/reliable-delivery.md) |
| Dynamic tenant/org/user preferences, quotas, or caches leaking across tenants | **Layered Settings, Features & Scoped Cache**: 5–7 layer resolution, non-authorizing Features, and scope-keyed caches | [Settings & Features](platform/settings.mdx) → [Cache](platform/cache.md) |
| Copying hundreds of lines of wiring for every new project | **pangolin CLI**: Scaffold standalone projects with auth, DB, and tenant isolation plus module presets and diagnostics | [Generated Bookstore Tutorial](tutorials/generated-bookstore.md) |
| Architecture drift, UOW/permission bypasses, or shadow packages as teams and AI coding agents scale | **Static Guardrails & AI Context Supply**: `tools/archguard` and the external gate `pangolin check` (with `archguard_test.go` anti-tamper checks and zero escape budget) catch architectural and data-boundary violations before commit; `pangolin new` ships 4 AI rule files (`AGENTS.md`, `CLAUDE.md`, Copilot, Cursor) alongside `llms.txt` and `pangolintest` for a tight fix loop | [ArchGuard & Anti-Patterns](reference/archguard-and-anti-patterns.md) → [Capability Catalog](getting-started/capability-catalog.md) |

---

## Recommended Learning Path

Follow these 4 stages in order. **Steps 1–3 require only Go and Git — no Docker or database needed**:

```text
[Stage 1: Zero External Services (~20 min)]
  1. Installation ──▶ 2. Quickstart (hello) ──▶ 3. Architecture Overview
          │
          ▼
[Stage 2: Core Assembly (~30 min)]
  4. Configurable Greeting Service ──▶ 5. Modules & DI (incl. multi-module Contract demo)
          │
          ▼
[Stage 3: Real Database & Security Flows (Docker required)]
  6. Bookstore Full API ──▶ 7. Transaction Propagation (Required vs RequiresNew)
          │
          ▼
[Stage 4: Adopt in Your Real Project]
  8. Scaffold with CLI ──▶ 9. Deep-dive into data, multi-tenancy, events, and jobs as needed
```

1. **[Installation](getting-started/installation.md)**: Create a standalone `hello-pangolin` Go module and install `panGOlin v0.11.1`.
2. **[Quickstart](getting-started/quickstart.mdx)**: Build your first module and run it with graceful shutdown via `app.Run`.
3. **[Architecture Overview](concepts/architecture.md)**: Understand layer boundaries, lifecycle phases, and the request pipeline. Starting with v0.9.0, explore [entities](domain/entity.md) and [value objects](domain/value-objects.md), see how [aggregate roots](domain/aggregate-root.md) enforce rules, a [domain service](domain/domain-service.md) calculates discounts, a [repository](domain/repository.md) saves orders and [domain events](domain/domain-event.md) convey results. Put all six concepts together in the [bookstore checkout API](domain/checkout.mdx).
4. **[Greeting Application](tutorials/greeting-application.mdx)**: Combine constructor DI, layered configuration, and environment overrides.
5. **[Bookstore Tutorial](tutorials/bookstore.md)**: Run PostgreSQL, NATS, and a demo IdP to exercise transactions, tenant isolation, and background event projection.
6. **[CLI Generated Bookstore](tutorials/generated-bookstore.md)**: Scaffold a standalone application with `pangolin new`.
7. **[ArchGuard & Anti-Patterns](reference/archguard-and-anti-patterns.md) / [Capability Catalog](getting-started/capability-catalog.md)**: See how `tools/archguard`, `pangolin check`, and scaffolded AI rule files enforce layer, UOW, and permission boundaries; when working with AI coding agents, pass the site root's `llms.txt` (or `llms-full.txt`) as context.

> **Two Bookstore Samples Note**: Keep the two samples distinct as you read:
> - **Repository sample** (`examples/bookstore`, see [Bookstore Tutorial](tutorials/bookstore.md)): Book creation returns **HTTP 201**, includes a `version` field, and pairs with a separate event worker.
> - **CLI-generated standalone project** (see [CLI Generated Bookstore](tutorials/generated-bookstore.md)): Create and read both return **HTTP 200** with streamlined `id` and `title` fields as a clean starting point.

For standalone runnable snippets, see **[Package Samples](samples/index.md)**.

---

## Release History & Current Scope (`v0.12.0-dev`)

This branch tracks the in-development **`panGOlin Framework v0.12.0-dev`** release; the latest published stable release is **`v0.11.1`**. Released snapshots (`v0.11.1`, `v0.11.0`, `v0.10.0`, `v0.9.2`, `v0.9.1`, `v0.8.5`, `v0.8.3`, `v0.8.2`, `v0.8.1`, `v0.7.1`, `v0.6.0`, `v0.5.1`, `v0.4.0`, `v0.3.0`, `v0.2.0`, and `v0.1.0`) remain frozen in the version switcher; `v0.7.0` and `v0.9.0` are retracted and superseded by `v0.7.1` and `v0.9.1`+.

- **v0.1.0** — Core Foundation
  - Modules & UOW: Root assembly with constructor DI, layered config, graceful shutdown, UOW (`Required` / `RequiresNew`), and `CommandResult` / `QueryResult`
  - Data & Security: Neutral PostgreSQL / MySQL / SQLite access, extensible authentication, multi-tenancy, and optional organization governance
  - Events & Tooling: Local Event / Outbox / Inbox, durable Jobs, OpenTelemetry, scoped Settings / Features / Cache, optional SignalR, and `pangolin` CLI
- **v0.2.0** — Cross-DB Engineering & Tri-Locale Docs
  - Data & Config: [Modular resource overlay (`kernel/vfs`)](fundamentals/vfs.md), [`EnvSource` naming styles](fundamentals/configuration.mdx), [Entity-First](data/entity-first.md), [DataFilter](data/data-filtering-and-queries.md), [`persistence/bob`](data/bob-adapter.md), and [seeding](data/seeding.md)
  - Quality & Docs: [Architecture guardrails (`tools/archguard`)](reference/archguard-and-anti-patterns.md) and tri-locale documentation (`zh-Hant`, `en`, `ja-JP`)
- **v0.3.0** — Built-in Auth, KeyRing & HTTP Security (plus 18 `v0.2.0` fixes)
  - Identity & Authz: [Auth modules overview](security/auth-modules/overview.md) ([Accounts](security/auth-modules/accounts.md), [OIDC](security/auth-modules/oidc.md), [API Keys](security/auth-modules/api-keys.md), [Device Login](security/auth-modules/device-login.md)), [KeyRing](security/keyring.md), [single-tenant preset](security/single-tenant.md), and [permission registry / custom roles](security/authorization.mdx)
  - Web & Settings: [Encrypted settings & locks](platform/settings.mdx), [HTTP hardening](security/http-hardening.md), [embedded SPA](security/spa-hosting.md), and [API versioning / OpenAPI](security/api-versioning.md)
  - Fixes: [18 audit fixes (`PGL-001`–`PGL-018`) & upgrade guide](reference/upgrading.md)
- **v0.4.0** — Distributed Infrastructure & SaaS Operations
  - Cache, Locks & Rate Limits: [Typed/Batch cache](platform/cache.md) & [`platform/cache/redis`](platform/redis-adapter.md), [distributed locks](platform/distributed-locks-and-redis.md), and [multi-dimensional rate limiting](platform/rate-limiting.md)
  - Platform Services: [Runtime i18n & timezones](platform/i18n-and-timezones.md), [editions & quotas](platform/editions-and-quotas.md), and [Blob storage / `platform/blob/s3`](platform/blob-storage.md)
  - Audit & Integration: [Hash-chain audit & archival](platform/audit-logging.md), [5-field Cron](platform/jobs.md), [Outgoing Webhooks](platform/webhooks-and-sharelinks.md), and [Share Links](security/share-links.md)
- **v0.5.0** — Business Documents, Workflows & Multi-Service
  - Documents & Sequences: [State machine (`platform/statemachine`)](platform/state-machine.md), [atomic sequences & serial numbers](platform/serial-numbers.md), [object tags](modules/object-tags.md), and [object versioning](modules/object-versioning.md)
  - Orchestration: [DB-backed workflow (`modules/workflow`)](modules/workflow-and-saga.md) and [event-driven Saga](modules/process-manager-saga.md)
  - Multi-Service: [Signed context propagation](security/http-propagation.md), [dynamic definitions](platform/dynamic-definitions.md), [per-tenant DB routing](platform/multi-service-and-tenant-db.md), and [`ExtraProperties`](domain/extra-properties.md)
- **v0.6.0** — Public-Key OOB Auth & Audit Extensions
  - Auth Standardization: [`modules/pubkeyauth` (RFC 10027, superseding `modules/deviceauth`)](security/auth-modules/pubkey-auth.md)
  - Audit Extensions: [`platform/audit` four-layer extensions (`ExtraProperties`, sensitive-key guard, `record_attributes`, keyset cursor)](platform/audit-logging.md)
- **v0.7.x** — Cross-Module UOW & Unified DI Clock (`v0.7.0` retracted / superseded by `v0.7.1`)
  - `v0.7.0`: Aligned six DB stores with UOW; expanded [account lifecycle](security/auth-modules/accounts.md), [private-CA OIDC](security/auth-modules/oidc.md), [role lookup/cascade delete](security/authorization.mdx), [Base62 API keys](security/auth-modules/api-keys.md), and [offline audit verification](platform/audit-logging.md)
  - `v0.7.1`: Zero-dep [`kernel/clock` DI clock](fundamentals/clock.md), [5 clock anti-bypass rules](reference/archguard-and-anti-patterns.md), and strict release pre-push locks
- **v0.8.x** — Security Fencing, Adoption Fixes & Row Locks
  - `v0.8.0`: [Creator-bound API keys (`4920001`)](security/auth-modules/api-keys.md), [OIDC generation/`LinkID` fences](security/auth-modules/oidc.md), [Blob hard quota leases](platform/blob-storage.md), and full PostgreSQL `FORCE RLS`
  - `v0.8.1–v0.8.2`: [Idle-timeout & `IssuerURL` fixes](security/auth-modules/accounts.md), [out-of-order migration backfills](data/migrations.md), [`AuthzTimingInUOW`](security/authorization.mdx), [`RowLock` / `AdvisoryXactLock`](data/database.md), and [API key pagination (`4930001`)](security/auth-modules/api-keys.md)
  - `v0.8.3–v0.8.5`: MySQL Organization/Jobs FK & PG reader role fixes, and [effective permission list](security/authorization.mdx) fix
- **v0.9.x** — Nested UOW, Web/MVC, OIDC Server & AI/MCP (`v0.9.0` retracted / superseded by `v0.9.1`)
  - `v0.9.0–v0.9.1`: [Nested UOW & Value Objects](data/value-objects.md), [`modules/oidcserver`](security/auth-modules/oidcserver.md), [HTTP middleware](security/http-middleware.md), [MVC/Pages/web assets](security/web-resources-mvc-pages.md), [AI/Workspace/MCP](ai/index.md), [`persistence/ent`](data/ent-adapter.md), and real `go get` CI gate
  - `v0.9.2`: [`modules/pubkeyauth` live owner account liveness check](security/auth-modules/pubkey-auth.md) (fail-closed `Config.Accounts`)
- **v0.10.0** — AI Iron Cage, `pangolintest`, Scope DAG & Dual-Mode PG RLS
  - Developer Experience: [Capability & Package Catalog](getting-started/capability-catalog.md) (pinned in `llms.txt`), [`pangolintest` harness](reference/testing-harness.md), and [`--preset crud` / `modules/books/`](reference/cli.md)
  - Isolation & Data: [Optional `kernel/uid`](fundamentals/uid.md), [dual-mode PostgreSQL RLS & `reconcile-rls`](data/postgresql.md), and [custom/parallel Scope DAG SPI](security/resource-scopes.md)
  - Boundaries & Guardrails: [`CORS`/`CSRF`/`SSE`/streaming](security/http-middleware.md), [multi-mode API versioning](security/api-versioning.md), [`platform/httpclient` & RFC 8693 exchange](security/http-propagation.md), and [`pangolin check` iron cage](reference/archguard-and-anti-patterns.md)
- **v0.11.0** — Enterprise Compliance, Business Collaboration, Distributed Cache & Ops Control Plane
  - Scope & Compliance: [`security/scope/hierarchy`, `persistence/scopecatalog` & `--preset scope`](security/resource-scopes.md), and [PII field encryption, blind indexes & audit diff](security/pii-and-audit-diff.md)
  - Collaboration & Files: [Object metadata, edit locks & share links v2](modules/object-collaboration.md), [mail & in-app notifications](modules/notifications-and-mail.md), and [file management, CSV & isolated `platform/tabular/excel`](modules/file-management-and-tabular.md)
  - Approvals, Cache & Ops: [Approvals & dynamic workflow](modules/approvals-and-dynamic-workflow.md), [`kernel/cache` unified cache port & 12 hot-path caches (ADR27)](platform/cache.md), and [tenant management & Events/Jobs HTTP control planes](platform/tenant-management-and-ops.md)
- **v0.11.1** — Hotfix
  - Authority snapshot reuse: [`security/scope/hierarchy`](security/custom-scope-hierarchy.md) propagates its active read-only `*sql.Tx` snapshot via `internal/readsnapshot` across `modules/organization` and `tenancy/database.Authority.Check` outside a UOW, preventing pool exhaustion deadlocks and torn ancestor/tenant reads
  - Single-tenant cache compatibility: [`kernel/cache.Key`](platform/cache.md) decouples an unexported `host` flag from `Partition`, allowing default single-tenant `tenancy.DefaultHostTenantID` (`"host"`) keys while keeping them disjoint from `HostKey` (`:h:`)
- **v0.12.0-dev** — Decisions & Rules, Passwordless Auth, SCIM 2.0, Secrets, External Authz & Paging DTOs (In Development)
  - Decisions & Rules Engine: [`modules/decisions`, `cel`, `stateful`, `ai`, and `modules/workflow/cel`](modules/decisions-and-rules.md) (`4970001`–`4970003`) and [conditional dynamic workflows](modules/approvals-and-dynamic-workflow.md)
  - Passwordless & Directory Sync: [WebAuthn / Passkeys (`modules/identity/webauthn`, `4970004`, `4970006`)](security/auth-modules/webauthn.md) and [SCIM 2.0 (`modules/scim`, `4970005`)](security/auth-modules/scim.md)
  - Config & Secrets: [Reorderable `config.Builder`, multi-source `SecretStore`, `kernel/config/oskeyring`](fundamentals/secrets.md), and [`pangolin secrets` CLI](reference/cli-secrets.md)
  - Dynamic & External Authz (Mode C / ADR-28): [`security/scope/external`, `RoleTemplateStore` (`4980001`), `modules/externalcred` (`4980002`–`4980003`), `modules/decisions/policy`](security/dynamic-and-external-authorization.md), `--authority external`, and non-blocking `CheckAuthzDesign`
  - Unified Paging & Query DTOs (ADR-29): [`application/paging`, keyset SQL, `DecodeQuery`, `TypedQueryEndpoint`, automatic OpenAPI 3.1 DTO schemas, and 5-module `Paged*Store`](data/paging-and-dto.md)

> **Usage Boundary**: Public docs cover only implemented and verified features. Before adopting in production, review **[Feature Compatibility & Support Boundaries](reference/compatibility.md)** for database and module boundaries.

---

## Design Inspiration & Acknowledgements

panGOlin Framework is an independently maintained Go modular application framework. Its modular monolith layering, Unit of Work model, multi-tenant and resource Scope isolation, layered settings and feature flags, and documentation organization draw inspiration from open-source enterprise frameworks such as [ABP Framework](https://abp.io/).

## License

panGOlin Framework is licensed under the **Apache License, Version 2.0** (see `LICENSE` and `NOTICE` in the repository root). Application code generated by the `pangolin` CLI may be licensed however you choose; only the bundled `framework/` runtime source retains Apache-2.0 and its attribution notices.
