---
title: Feature Compatibility & Support Boundaries
description: Overview of all verified capabilities, three-database platform neutralization, toolchain versions, and explicit boundaries on the panGOlin v0.4.0-dev track.
---

This page covers the **panGOlin Framework v0.4.0-dev** development track (released `v0.3.0`, `v0.2.0`, and `v0.1.0` matrices are preserved separately under **`v0.3.0`**, **`v0.2.0`**, and **`v0.1.0`** in the version switcher). Before adopting a capability in production, check its verified support boundaries below.

---

## 1. Core & Platform Capability Matrix

| Capability | Delivered & Verified on v0.4.0-dev (from v0.3.0) ✅ | Explicit Boundaries to Note Before Adoption ⚠️ |
|---|---|---|
| **Modules & Lifecycle** | Root type-dependency DAG, stable topological sort, three-stage Configure, graceful shutdown drain, `kernel/vfs` resource overlay | Runtime dynamic module hot-swapping is intentionally not supported |
| **Dependency Injection (DI)** | Constructor auto-wiring, `AddSingleton` / `AddTransient` / `AddOperation`, generic `Resolve[T]`, `rt.OpenScope`, cross-module `Export`, explicit `Replace` tracking | Singletons must not capture Operation-scoped services; constructors must return concrete types |
| **Configuration** | `defaults < file < environment < cli` precedence, `EnvSource` naming styles, and required/URL validation | File and environment variable loading must be wired explicitly at the app entrypoint |
| **Unit of Work (UOW)** | `application.CommandResult` / `QueryResult`, `Required` / `RequiresNew`, three isolation levels, deadlines, `UOW_COMMIT_UNKNOWN`, completion hooks | No non-transactional writes, savepoints, `Suppress`, cross-DB atomic commits, or implicit retries |
| **Entity-First & Neutral Data Access** | `domain` capability interfaces, generic `persistence/datafilter`, `EntityMeta[T]`, `DialectFromConfig`, `persistence/seed`, and `persistence/database` across **PostgreSQL, MySQL, and SQLite** | Engine differences are checked truthfully via `database.Admit` (no native `FORCE RLS` on MySQL/SQLite; no per-tx ReadOnly on SQLite); the `pangolin new` scaffold still defaults to PostgreSQL assembly |
| **Application / HTTP** | Unified Command/Query policies, 2xx only after commit, short transactions for `StreamOperation`, Problem Details, trusted proxy `ClientResolver`, `SecurityHeaders` (`Default`/`Admin`), embedded `SPAHandler`, and `VersionedRouter` (RFC 9745/8594 `Deprecation`/`Sunset`) | HTTP `Command` refuses to join an outer UOW; streaming connections cannot be wrapped in one long transaction |
| **Auth, KeyRing & Identity Modules** | Protocol-neutral `identity.Verifier` / `Pipeline`, RS256 JWKS, `security/authn.KeyRingJWT` (`HS256`/`EdDSA`/`ES256`/`RS256`), `security/keyring` (3-DB auto-init + AES-256-GCM envelope encryption), `modules/identity` (Argon2id, sessions, refresh rotation + replay family revocation, approval queue, TOTP, Impersonation), isolated `modules/identity/oidc`, `modules/apikey`, and `modules/deviceauth` (Ed25519 + HTTP request signing) | Cookie writes require CSRF protection; `modules/identity/oidc` lives in its own Go sub-module; CLI QR rendering stays outside server packages |
| **Multi-Tenancy, Single-Tenant & Authz** | Live eligibility authority (`tenancy/database` across **PostgreSQL / MySQL / SQLite**), `tenancy.NewSingleTenant` preset, revision re-validation on new root UOWs, default-deny + user deny precedence, ABP-style `policy.Registry`, 3-DB `security/policy/database` roles/grants, `security/policy/http`, and `archguard` undefined permission scanning | Authority failures fail closed; never trust tenant/scope claims from request DTOs; MySQL/SQLite rely on app-layer owner enforcement checked via `database.Admit` |
| **Organization Governance (Optional)** | `modules/organization` (supports **PostgreSQL / MySQL / SQLite** via `AuthorityDB` + `Dialect` + `MigrationsFor`, preserving `AuthorityPool` PG compatibility, HTTP handlers, ownerless recovery, Bundle v1 provider replacement) | Parent scopes are not a union of child data; cannot downgrade directly to `tenant-only` once non-tenant data exists; PostgreSQL adds a DB revocation trigger while MySQL/SQLite sync at the app layer |
| **Audit & Idempotency** | `platform/audit` (`NewRecorder`) and `persistence/idempotency` (`Config.Dialect`) across **PostgreSQL / MySQL / SQLite**; same-transaction required audit, separate security-denial log, DB unique-key idempotency reservation/replay, and `Unknown` reconciliation | Result protector (encryption/encoding) and retention window must be configured explicitly per deployment |
| **Database Migrations** | `migration.New(db, dialect, ...)` with Goose across **PostgreSQL (advisory lock), MySQL (`GET_LOCK`), and SQLite**, plus per-package `MigrationsFor(engine)` and read-only startup compatibility check | Deployment and API roles must remain separated with least privilege; API startup never executes DDL |
| **Events & Realtime** | Versioned registry, local FIFO bus, driver-neutral `events/database` (**PostgreSQL / MySQL / SQLite** Outbox/Inbox) alongside `events/postgres` (PG GUC permit-slot backpressure), lease fencing, NATS JetStream, optional SignalR realtime | At-least-once delivery—external side effects need stable idempotency keys; `--realtime` projects require a separate Outbox worker; DB trigger permit slots remain PostgreSQL-specific (`events/postgres`); other broker adapters are not yet included |
| **Persistent Background Jobs** | Driver-neutral `platform/jobs/database` (**PostgreSQL / MySQL / SQLite**) alongside `platform/jobs/postgres` (PG GUC permit slots); one-shot/delayed jobs, versioned registry, leases, cancellation, bounded retries, same-transaction audit replay | At-least-once execution (handlers must be idempotent); advanced cron scheduling is not yet included |
| **Observability & Operations** | Explicit OpenTelemetry injection, redacted JSON logs, `/livez` / `/readyz`, DB-level bounded backpressure and `QUEUE_PRESSURE` alerts, `tools/archguard` static guardrails | Exporter / sampling / retention are configured by the app; unbounded tenant/org labels are forbidden in metrics |
| **Settings, Features & Cache** | 5–7 layer settings, 3-DB `platform/settings/database`, AES-256-GCM encrypted settings, config locks (`Locked`), resolution `Chain` inspection, list pre-delete hooks, cross-node reload, `platform/settings/http`; Boolean/Quota/Enum + ceiling; Scoped Memory Cache | `Memory Cache` is single-process only; Redis adapter is planned for v0.4.0 |
| **panGOlin CLI** | `new` (`tenant-only` / `organization` / `--realtime`), `module add --preset service`, `migrate`, `seed`, `doctor --live`, `generate openapi`, `upgrade` | `--preset crud` is explicitly unsupported; multi-version OpenAPI is exported directly from live routes via `VersionedRouter.OpenAPIHandler` / `WriteOpenAPIFiles`; generated projects bundle a matching `framework/` directory (verified and upgraded via `pangolin upgrade`) |

---

## 2. Verified Toolchain & External Dependency Versions

- **Go**: `1.27.4`
- **Full 3-database platform verification stack**: PostgreSQL `18.7`, MySQL `8.4`, embedded pure-Go SQLite (`modernc.org/sqlite`, requiring neither CGO nor an external DB process), plus NATS `2.15.3` (JetStream FileStorage)
- **Basic tutorial requirements**: Zero external services—Go only (running full repo examples also requires Git).

> **Two Bookstore Samples Note**: CLI-generated projects (HTTP 200, `id`/`title`) and the repository's `examples/bookstore` (HTTP 201, `id`/`title`/`version`) are two separate demos; see the [Generated Bookstore Tutorial](../tutorials/generated-bookstore.md) and [Bookstore API Reference](bookstore-api.md).
