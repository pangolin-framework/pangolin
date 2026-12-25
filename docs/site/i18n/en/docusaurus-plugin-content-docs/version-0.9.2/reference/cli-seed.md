---
title: "Data Seeding: pangolin seed"
sidebar_label: seed
description: Reference for pangolin seed CLI flags, --dry-run module DAG preview, and forwarding idempotent seeding execution to go run ./cmd/seed.
---

:::tip[New in v0.2.0]
This page documents a feature introduced in **v0.2.0** (not available in `v0.1.0`).
:::

> **Related Commands**: For database schema migrations, see **[Database Migrations: `pangolin migrate`](cli-migrate-doctor.md)**. For offline and live health checks, see **[Environment Diagnostics: `pangolin doctor`](cli-doctor.md)**.
>
> **Working Directory Reminder**: Run every command on this page from the **generated project root directory**.

---

## Syntax and Flags

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

| Flag | Description |
|---|---|
| `--dry-run` | Computes the module DAG topological order from `pangolin.json` and prints the modules and tenants that would run without modifying data |
| `--tenant` | Specifies a single tenant ID or comma-separated list of tenant IDs (defaults to `host`) |
| `--module` | Runs seeders for the specified module only |

## How It Works

- Without `--dry-run`, the CLI forwards arguments to `go run ./cmd/seed` inside the project.
- For Seed Contributors, multi-tenant isolation, and idempotent `seed.EnsureEntities` writes, see **[Data Seeding](../data/seeding.md)**.

## Next Steps

- Export the OpenAPI 3.1 specification: go to **[Spec Export: `pangolin generate openapi`](cli-openapi-upgrade.md)**.
- Safely upgrade the bundled `framework/` runtime: go to **[Safe Upgrade: `pangolin upgrade`](cli-upgrade.md)**.
