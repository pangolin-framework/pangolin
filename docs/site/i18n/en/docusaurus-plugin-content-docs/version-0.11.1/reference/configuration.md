---
title: Bookstore Configuration Reference
sidebar_label: Bookstore Config
description: Environment variables, CLI flags, and recommended starter tuning values for Jobs and observability in the built-in Bookstore sample API and background worker.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Scope Note**: These settings apply exclusively to the framework repository's built-in `examples/bookstore` sample (see the [Bookstore Tutorial](../tutorials/bookstore.md)). If you are running a **CLI-generated standalone project** (which uses variables such as `PANGOLIN_MIGRATION_DSN` and `PANGOLIN_API_PORT`), consult the **[pangolin CLI Reference](cli.md)** instead.

The API and Worker are two separate processes; configure the corresponding variables in each process's terminal or container environment.

---

## 1. Environment Variables

| Environment Variable | Process | Required | Purpose & Tutorial Example Value |
|---|---|---|---|
| `PANGOLIN_DSN` | API, Worker | Yes | PostgreSQL connection string for each process's least-privilege role (`pangolin_app` for API, `pangolin_worker` for Worker) |
| `PANGOLIN_ISSUER` | API | Yes | Trusted JWT issuer (tutorial: `http://127.0.0.1:18180`) |
| `PANGOLIN_JWKS_URL` | API | No | Override JWKS public key URL; defaults to `${PANGOLIN_ISSUER}/jwks.json` when omitted |
| `PANGOLIN_NATS_URL` | Worker | Yes | NATS server connection URL (tutorial: `nats://127.0.0.1:14322`) |
| `PANGOLIN_NATS_STREAM` | Worker | Yes | JetStream stream name (tutorial: `BOOKSTORE_DEMO`) |
| `PANGOLIN_NATS_SUBJECT` | Worker | Yes | Subscription subject (tutorial: `bookstore.demo.book_created`) |
| `PANGOLIN_WORKER_TENANTS` | Worker | Yes | Comma-separated list of tenants handled by the worker (tutorial: `tenant-a,tenant-b`) |

> **Security Reminder**: The Bookstore sample uses a fixed JWT audience of `pangolin-bookstore`. Always inject database passwords and secrets from a trusted environment or secret manager—never pass them in CLI arguments or log them.

---

## 2. Command-Line Flags

| Flag | Default | Purpose |
|---|---|---|
| `-listen` | `127.0.0.1:18081` | HTTP listen address for the API (the tutorial sets `127.0.0.1:18181` to avoid port conflicts) |
| `-run-for` | `0` (run indefinitely) | Automatic graceful-shutdown duration (e.g., `-run-for 10s`, commonly used in automated verification) |

Example (run from the `pangolin` repository root with API environment variables set):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181 -run-for 10s
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181 -run-for 10s
```

</TabItem>
</Tabs>

---

## 3. Designing Configuration and Default Limits in Your Own App

Your own application does **not** need to copy Bookstore's environment variable names; use `config.Source` as described in [Application Configuration](../fundamentals/configuration.mdx) to map and validate your own settings cleanly.

If your project enables persistent Jobs and OpenTelemetry observability, you can start from these verified **baseline defaults** and tune them for your workload:
- **Jobs Policy Starter Values** (see [Persistent Background Jobs](../platform/jobs.md)): `Lease=30s`, `ExecutionTimeout=20s`, `CleanupTimeout=5s`, `PollInterval=100ms`, `Concurrency=4`, `BatchSize=32`, `MaxAttempts=8`, `Retry=250ms–30s`, `Jitter=0.2`, `MaxPending=100000`, `Retention=720h`.
- **Observability & Health Check Starter Values** (see [Observability & Health Checks](../platform/observability.mdx)): Explicitly inject OpenTelemetry Providers and Exporters with explicit sampling rates and retention periods; start health-check timeouts around `2s`, and periodically report queue stats and connection pool utilization.
