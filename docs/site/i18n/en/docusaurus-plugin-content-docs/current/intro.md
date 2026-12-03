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

## Development Track (`v0.3.0-dev`)

This documentation tracks **panGOlin Framework v0.3.0-dev** (the released `v0.2.0` and `v0.1.0` snapshots are preserved separately under **`v0.2.0`** and **`v0.1.0`** in the version switcher), building on the `v0.2.0` deliverables:

- [Modular Resource Overlay (`kernel/vfs`)](fundamentals/vfs.md)
- [`kernel/config` `EnvSource` naming styles](fundamentals/configuration.mdx)
- [Entity-First & Config-Driven Portability](data/entity-first.md)
- [Type-Safe DataFilter & Query Building](data/data-filtering-and-queries.md)
- [Optional `persistence/bob` sub-module adapter](data/bob-adapter.md)
- [Data Seeding (`persistence/seed`) & `pangolin seed`](data/seeding.md)
- [Architecture Guardrails (`tools/archguard`) & AI Anti-Patterns](reference/archguard-and-anti-patterns.md)
- Multi-language documentation (`zh-Hant`, `en`, `ja-JP`)
- **v0.3.0 Additions & `v0.2.0` Defect Fixes**: [Built-in Auth Modules (`modules/identity`, TOTP, Impersonation, `modules/identity/oidc`, `modules/apikey`, `modules/deviceauth`)](security/identity-and-auth-modules.md), [Persistent KeyRing & Envelope Encryption (`security/keyring`)](security/keyring.md), [Permission Definition Registry, Custom Roles & ArchGuard Checks](security/authorization.mdx), [Encrypted Persistent Settings, Config Locks & Resolution Chain](platform/settings.mdx), [HTTP Hardening, Single-Tenant Preset & API Versioning](security/api-governance-and-hardening.md), and [18 `v0.2.0` Audit Defect Fixes (`PGL-001`–`PGL-018`) & Upgrade Guide](reference/upgrading.md)
