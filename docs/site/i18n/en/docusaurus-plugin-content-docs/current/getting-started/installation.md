---
title: Installation and Project Setup
sidebar_label: Installation
description: Set up your Go environment, create a standalone application module, and install the panGOlin v0.10.0 package and CLI.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

After completing this page, you will have a brand-new Go project **`hello-pangolin`** in your working directory with the public `panGOlin v0.10.0` module installed (and optionally the `pangolin` CLI for project scaffolding).

---

## 1. Environment and Prerequisites

### For getting started (this page and the first tutorials), you only need:
- **Go 1.27.4** (or a compatible newer version): run `go version` in your terminal to verify.
- Any Go editor (such as VS Code with the Go extension, or GoLand).

### Not needed yet:
- Docker, PostgreSQL, NATS, Node.js, or Python — you will only need those when you reach the [Bookstore Tutorial](../tutorials/bookstore.md) or the [Transaction Propagation Tutorial](../tutorials/transactions.mdx).
- **Git** is only needed later if you want to clone the repository to run the built-in complete examples (`examples/basics`, `examples/moduleapp`, `examples/bookstore`).

---

## 2. Create Your Project and Install panGOlin

Create your own **`hello-pangolin`** project in any working directory and add `v0.10.0` via standard `go get`:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
mkdir hello-pangolin
cd hello-pangolin
go mod init example.com/hello-pangolin
go get github.com/pangolin-framework/pangolin@v0.10.0
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
mkdir -p hello-pangolin
cd hello-pangolin
go mod init example.com/hello-pangolin
go get github.com/pangolin-framework/pangolin@v0.10.0
```

</TabItem>
</Tabs>

Once finished, `go.mod` will pin `github.com/pangolin-framework/pangolin v0.10.0`.

> **Do not run `go mod tidy` yet**: because `hello-pangolin` does not contain any `.go` files yet, running `go mod tidy` now will remove the unused `require` entry. You will run `go mod tidy` after creating `main.go` on the next page.

---

## 3. Install the `pangolin` CLI (Optional)

If you want to use the framework CLI to scaffold a complete modular monolith project, add business modules, or run project health checks, install the matching CLI version with `go install`:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0
pangolin --version
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0
pangolin --version
```

</TabItem>
</Tabs>

The expected output is `0.10.0` (make sure the `bin` directory under `go env GOPATH` is on your `PATH`). See the [pangolin CLI Reference](../reference/cli.md) for all commands and flags.

---

## 4. Choose Your Next Step

Pick the starting point that matches your goal:

- **Write your first app from scratch (recommended for beginners)**: keep your terminal in `hello-pangolin` and go to **[Your First Application](quickstart.mdx)** to get `Hello, panGOlin!` running in 3 minutes.
- **Scaffold a complete project immediately**: if you want to skip manual wiring and generate a standalone project with authentication, PostgreSQL, and multi-tenant isolation using the CLI, head to **[Build Your Own Bookstore with the CLI](../tutorials/generated-bookstore.md)** (full CLI reference in [pangolin CLI Reference](../reference/cli.md)).
- **Run the built-in repository samples**: clone the `v0.10.0` repository, change into `pangolin/examples/basics`, and run `go run ./hello`. All database-free examples are indexed in **[Package Samples Overview](../samples/index.md)**.
