---
title: panGOlin User Guide
slug: /
description: A modular application framework for Go engineers with explicit DI, strict Unit of Work, fail-closed multi-tenancy, and reliable events.
---

**panGOlin** is a modular application framework for medium-to-large **Go applications**. It lets teams ship a clean **Modular Monolith** today with explicit module boundaries, strict Unit of Work transactions, fail-closed tenant/scope isolation, and reliable Outbox/Inbox events — while keeping the path open to split services later.

## Quick Learning Path

1. **[Installation](getting-started/installation.md)**: Create a standalone Go module and install panGOlin.
2. **[Quickstart](getting-started/quickstart.mdx)**: Build your first module and run it with graceful shutdown.
3. **[Architecture Overview](concepts/architecture.md)**: Understand layer boundaries, lifecycle phases, and the request pipeline.
4. **[Greeting Application](tutorials/greeting-application.mdx)**: Combine constructor DI, layered configuration, and environment overrides.
5. **[Bookstore Tutorial](tutorials/bookstore.md)**: Run PostgreSQL, NATS, and a demo IdP to exercise transactions, tenant isolation, and events.
6. **[CLI Generated Bookstore](tutorials/generated-bookstore.md)**: Scaffold a standalone application with `pangolin new`.

For standalone runnable snippets, see **[Package Samples](samples/index.md)**.

## Current Release Scope (`v0.7.1`)

This documentation covers **panGOlin Framework v0.7.1** (released `v0.6.0`, `v0.5.1`, `v0.4.0`, `v0.3.0`, `v0.2.0`, and `v0.1.0` snapshots are preserved separately under **`v0.6.0`**, **`v0.5.1`**, **`v0.4.0`**, **`v0.3.0`**, **`v0.2.0`**, and **`v0.1.0`** in the version switcher; `v0.7.0` is retracted and superseded by `v0.7.1`):

- [Modular Resource Overlay (`kernel/vfs`)](fundamentals/vfs.md)
- [`kernel/config` `EnvSource` naming styles](fundamentals/configuration.mdx)
- [Entity-First & Config-Driven Portability](data/entity-first.md)
- [Type-Safe DataFilter & Query Building](data/data-filtering-and-queries.md)
- [Optional `persistence/bob` sub-module adapter](data/bob-adapter.md)
- [Data Seeding (`persistence/seed`) & `pangolin seed`](data/seeding.md)
- [Architecture Guardrails (`tools/archguard`) & AI Anti-Patterns](reference/archguard-and-anti-patterns.md)
- Multi-language documentation (`zh-Hant`, `en`, `ja-JP`)
- **v0.3.0 Additions & `v0.2.0` Defect Fixes**: [Built-in Auth Modules Overview](security/auth-modules/overview.md) ([Accounts & Login](security/auth-modules/accounts.md), [OIDC](security/auth-modules/oidc.md), [API Keys](security/auth-modules/api-keys.md), [Device Login](security/auth-modules/device-login.md)), [Persistent KeyRing (`security/keyring`)](security/keyring.md), [Single-Tenant Preset](security/single-tenant.md), [Permission Definition Registry & Custom Roles](security/authorization.mdx), [Encrypted Persistent Settings & Config Locks](platform/settings.mdx), [HTTP Hardening & SPA](security/http-hardening.md), [API Versioning & OpenAPI](security/api-versioning.md), and [18 `v0.2.0` Audit Defect Fixes (`PGL-001`–`PGL-018`) & Upgrade Guide](reference/upgrading.md)
- **v0.4.0 Additions (Distributed Infrastructure & SaaS Operations)**: [Typed/Batch/Ephemeral Cache & isolated `platform/cache/redis` sub-module](platform/cache.md), [Distributed Locks (Memory / PG Advisory Lock / Redis Lua + Fencing Tokens)](platform/distributed-locks-and-redis.md), [Multi-Dimensional Rate Limiting & Login Throttling](platform/rate-limiting.md), [Runtime i18n (VFS + DB overrides + `archguard` key check) & Tenant Timezones](platform/i18n-and-timezones.md), [Editions & Plans (`platform/features`)](platform/features.md), [Blob Containers (Local + isolated `platform/blob/s3` + Quota & Orphan GC)](platform/blob-storage.md), [Audit SHA-256 Hash-Chain / Verify-Before-Delete Archival & Stdlib 5-Field Cron Scheduling](platform/jobs.md), and [Outgoing Webhooks (SSRF protection / dual-secret rotation) & Share Links](platform/webhooks-and-sharelinks.md)
- **v0.5.0 Additions (Business Documents, Workflows & Multi-Service Evolution)**: [Declarative State Machine & 3-DB Transition History (`platform/statemachine`)](platform/state-machine.md), [Atomic 3-DB Sequences & Odometer Serial Number Dispenser (`platform/sequence` + `modules/serialnumber` with `OverflowTiers`)](platform/serial-numbers.md), [Object Tags & Isolated ShareLink Bridge (`modules/objecttags`)](modules/object-tags.md), [Object Versioning, Canonical Dedup & Blob Overwrite Bridge (`modules/objectversioning`)](modules/object-versioning.md), [DB-Backed Workflow Engine & Event-Driven Saga (`modules/workflow` + `modules/processmanager`)](modules/workflow-and-saga.md), and [Signed Context Propagation, Dynamic Definitions, Hybrid Per-Tenant DB Routing & Entity `ExtraProperties`](platform/multi-service-and-tenant-db.md)
- **v0.6.0 Additions (Standardized Public-Key Out-of-Band Auth & Four-Layer Audit Extensions)**: [Public-Key Challenge-Response Authentication with Out-of-Band Enrollment (`modules/pubkeyauth`, RFC 10027 Section 6.1.16, superseding deprecated `modules/deviceauth`)](security/auth-modules/pubkey-auth.md) and [`platform/audit` / `platform/audit/http` four-layer extensions (`domain.ExtraProperties`, fail-closed sensitive-key guard, cross-3-DB B-Tree `record_attributes`, multi-action / keyset cursor pagination, and pluggable hashers)](security/http-and-audit.md)
- **v0.7.0 Additions & Fixes (Cross-Module UOW Alignment, Enterprise Auth/Policy/API-Key & Offline Audit Verification)**: Fixed OIDC `RequireApproval` `ExternalLink` persistence, kept-session revision continuity after password changes, and aligned six DB stores (`identity`, `oidc`, `pubkeyauth`, `apikey`, `keyring`, `settings`) with `persistence/uow`; expanded [optional email, account lifecycle, dynamic TTL & idle timeout](security/auth-modules/accounts.md), [enterprise private-network/custom-CA OIDC & pluggable `StateStore`](security/auth-modules/oidc.md), [policy role lookups, batch holder counts & cascade delete](security/authorization.mdx), [public-key revocation metadata & Base64 compatibility](security/auth-modules/pubkey-auth.md), [standard Base62 API key prefix/settings & revoke reasons](security/auth-modules/api-keys.md), and [audit archival dry-run preview & end-to-end offline archive chain verification](security/http-and-audit.md)
- **v0.7.1 Unified DI Clock & Static Anti-Bypass Guardrails (Supersedes & Retracts `v0.7.0`)**: Added zero-dependency [`kernel/clock` with host built-in DI injection](fundamentals/clock.md) (47 components migrated + 23 SQL `now()` DML queries parameterized), [5 `tools/archguard` clock anti-bypass rules & nested sub-module discovery](reference/archguard-and-anti-patterns.md), and [`retract v0.7.0` with strict two-stage release pre-push locks](reference/upgrading.md) (zero new database migrations)
