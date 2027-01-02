---
title: Package Samples Overview
sidebar_label: Package Samples
description: Find the source version, working directory, commands and expected output for each stage of the panGOlin examples.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

This page indexes all runnable panGOlin sample programs. Start with the foundational samples that require **no external services**, verify their behavior, and then copy or adapt the patterns into your own project.

**Choose the right source version.** Most samples below are included in the released **v0.11.1** tag (`external-authz`, `scoped-policy`, `outbox-inbox`, `startup-checks`, `commit-unknown`, and `paging-dto` live in the **`v0.12.0-dev`** development source). With a checkout in hand, run `cd examples/basics` from the repository root.

For the released **v0.11.1** basics, run `git clone --branch v0.11.1 https://github.com/pangolin-framework/pangolin.git` and enter the sample directory from the parent of the clone.

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
cd pangolin/examples/basics
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
cd pangolin/examples/basics
```

</TabItem>
</Tabs>

---

## Stage 1: Database-Free Samples (Go Only)

These samples do not require Docker, a database, or any external services and produce clear results in seconds:

| Learning Goal | Command | Expected Output Summary | Guide |
|---|---|---|---|
| First root-assembled app and graceful shutdown | `go run ./hello` | `Hello, panGOlin!` | [Your First Application](../getting-started/quickstart.mdx) |
| DI service registration, defaults, and env override | `go run ./root-greeting` | `Hello, World!` (becomes `Hello, Reader!` with `APP_NAME=Reader`) | [Greeting Application Tutorial](../tutorials/greeting-application.mdx) |
| Reading config, precedence override, and required validation | `go run ./configuration` | `Application: My App` | [Configuration](../fundamentals/configuration.mdx) |
| Multi-module typed dependency ordering and reverse shutdown | `go run ./root-lifecycle` | Starts `storage` -> `books`, stops `books` -> `storage` | [Application Startup and Shutdown](../fundamentals/application-startup.mdx) |
| Explicit module list and manual startup | `go run ./greeting-app` | `Hello, World!` | [Greeting application](../tutorials/greeting-application.mdx) |
| Inspect host readiness | `go run ./lifecycle` | `ready: true` after both starts, then reverse shutdown | [Application lifecycle](../fundamentals/application-startup.mdx) |
| Standalone low-level DI container (`di.NewRegistry` / `Seal`) | `go run ./dependency-injection` | `Hello, Alice!` | [Dependency Injection](../fundamentals/dependency-injection.mdx) |
| Permission evaluation, explicit User deny, and non-authorizing Features | `go run ./authorization` | `read allowed`, `write denied`, `feature enabled: write denied` | [Authorization and Resource Policy](../security/authorization.mdx) |
| Multi-scope hierarchy and dual-permission `ResourcePolicy` (`v0.12.0-dev`) | `go run ./scoped-policy` | 6 `true` lines (enterprise isolation, sibling org isolation, dual permission, and User deny) | [Authorization and Resource Policy](../security/authorization.mdx) |
| Mode C external authority, `RoleTemplateStore`, and `GrantAuthorizer` (`v0.12.0-dev`) | `go run ./external-authz` | `external authorization allowed` | [Dynamic & External Authz](../security/dynamic-and-external-authorization.md) |
| Modern Outbox/Inbox delivery, dedup, content conflict, and same-tx projection (`v0.12.0-dev`) | `go run ./outbox-inbox` | `outbox_dispatched=true`, `inbox_duplicate_deduped=true`, `inbox_content_conflict=true`, `inbox_projected=true views=1` | [Reliable Event Delivery](../events/reliable-delivery.md) |
| Startup `app.StartupChecks` and schema compatibility gate (`v0.12.0-dev`) | `go run ./startup-checks` | `incompatible_rejected=true started_before_migration=false`, `compatible_started=true started_after_migration=true` | [Application Startup and Shutdown](../fundamentals/application-startup.mdx) |
| `UOW_COMMIT_UNKNOWN` HTTP 503 mapping and idempotency reconciliation (`v0.12.0-dev`) | `go run ./commit-unknown` | `scenario_a_err_commit_unknown=true ... reconciled_state=succeeded`, `scenario_b_err_commit_unknown=true reconciled_state=unknown` | [Command Idempotency](../data/idempotency.md) |
| Unified paging, keyset SQL, `DecodeQuery`, and OpenAPI 3.1 (`v0.12.0-dev`) | `go run ./paging-dto` | `page1=2 has_more=true page2=1 replay_rejected=true`, `keyset_sql_ok=true`, `decoded_org=acme decoded_limit=2 openapi_params_ok=true` | [Paging & Query DTOs](../data/paging-and-dto.md) |
| Setting layers, quotas and tenant cache | `go run ./platform-services` | Eight lines including `Setting layers: [user tenant global config default]` and `Effective quota: 10` | [Settings and features](../platform/settings.mdx) |
| Creating and deserializing versioned Event Envelopes | `go run ./event-envelope` | Event ID, type, schema version, and book JSON | [Event Format and Design](../events/integration-events.mdx) |
| OpenTelemetry Trace, JSON Log, and `/livez` / `/readyz` | `go run ./observability` | `Trace correlated: true`, `/livez: 204`, `/readyz: 204` | [Observability and Health](../platform/observability.mdx) |

> **Note**: If `APP_NAME` is set in your terminal environment, the configuration and greeting samples will print that value instead; unset `APP_NAME` to restore the default output shown in the table.

---

## Domain model walkthrough

:::tip[New in v0.9.0]

[Bookstore checkout](../domain/checkout.mdx) connects six domain concepts through real HTTP endpoints. In `examples/basics` on **v0.11.1**, use `go run ./checkout` for an automated checkout and rollback, `go run ./checkout -serve` to try curl, and `go test ./checkout/...` to test the layers.

Read `bootstrap/checkout.go` to see how the checkout module exports `Confirmation` and `Inquiry`. Then follow the HTTP module in `bootstrap/server.go` to see how DI constructs a handler for each request.

:::

---

## Stage 2: Multi-Module Contracts Demo (Standalone Go Module, No External Services)

`examples/moduleapp` demonstrates how a real application splits into four modules — `store`, `catalog`, `pricing`, and `app` — where the contract owner places public interfaces in `catalog/contracts` and calls `Export` while keeping non-exported services inaccessible across modules.

Run from **`pangolin/examples/moduleapp`** in the repository:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Recommended 2s deadline for non-interactive runs
$env:MODULEAPP_DEADLINE = '2s'
go run .
Remove-Item Env:MODULEAPP_DEADLINE
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Recommended 2s deadline for non-interactive runs
MODULEAPP_DEADLINE=2s go run .
```

</TabItem>
</Tabs>

For the full source walkthrough and cross-module visibility rules, see **[Dependency Injection: Cross-Module Interface Contracts](../fundamentals/dependency-injection.mdx)**.

---

## Stage 3: Real Database and Full-System Samples (Docker Required)

These three guides cover the full bookstore, transaction exercises using its database and a separate CLI project tutorial.

1. **[Bookstore Full API and Event Worker](../tutorials/bookstore.md)**
   - Starts isolated PostgreSQL, NATS, and a local demo IdP.
   - Exercises login token issuance, book creation (HTTP 201), cross-tenant rejection (HTTP 403), and background Outbox/Inbox projection.
   - **Modern reference note**: `examples/bookstore` preserves the M1 E2E thin slice (including legacy `[]module.Module` bootstrap and the hand-rolled `Pool.Begin` `Replicator`); for new projects and AI agents, follow `pangolin new`, `checkout`, `moduleapp`, and `go run ./outbox-inbox`.
   - Key package guides:
     - `persistence/uow` -> [Transactions and Unit of Work](../data/unit-of-work.md)
     - `persistence/postgres` -> [PostgreSQL Adapter](../data/postgresql.md)
     - `security/authn` / `security/identity` -> [Extensible Authentication](../security/authentication.md)
     - `security/scope` / `tenancy` -> [Multi-Tenancy and Data Isolation](../security/multi-tenancy.md)
     - `events/outbox` / `events/inbox` / `events/nats` -> [Reliable Event Delivery](../events/reliable-delivery.md)
2. **[Transaction Propagation Walkthrough (`go run ./transactions`)](../tutorials/transactions.mdx)**
   - Reuses Bookstore's demo PostgreSQL; set `PANGOLIN_DSN` and run `go run ./transactions` from `examples/basics`.
   - Prints 5 `true` lines verifying `Required` root sharing, `RequiresNew` independent commits, parent rollback isolation, and old Scope invalidation.
3. **[Scaffold a Standalone Project with the CLI](../tutorials/generated-bookstore.md)**
   - Learn how to generate your own standalone project skeleton with `pangolin new`.

> **Additional samples requiring external services**: `examples/basics/jetstream` initializes the NATS JetStream stream for the Bookstore tutorial; `examples/realtime` demonstrates the SignalR realtime hub (see [SignalR Realtime](../platform/realtime.md)).
