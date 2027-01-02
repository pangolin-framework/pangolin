---
title: "Bookstore: Build an API with Authentication and a Database"
sidebar_label: Bookstore API
description: Start the complete Bookstore API and standalone event worker to verify JWT authentication, PostgreSQL transactions, cross-tenant 403 enforcement, asynchronous event projection, and source layout.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Where you are in the architecture**: **`[ End-to-End System Walkthrough: HTTP API + JWT IdP + PostgreSQL (UOW/RLS/Outbox) + NATS JetStream + Standalone Worker ]`**
>
> **Two Bookstore Examples**: This page uses the **complete two-process sample built into the framework repository (`examples/bookstore`)**, where creating a book returns **HTTP 201** with a `version` field. If you want to scaffold your own standalone project with the CLI (create/read both return HTTP 200 with only `id`/`title`), see **[Build Your Own Bookstore with the CLI](generated-bookstore.md)**.

:::info[Modern Reference Guidance for New Projects and AI Agents]
`examples/bookstore` preserves the M1 regression-test thin slice `Replicator` (`r.Pool.Begin`) and legacy `[]module.Module` bootstrap. Do not copy those patterns for new services; follow **[Build Your Own Bookstore with the CLI](generated-bookstore.md)**, [Bookstore Checkout Walkthrough](../domain/checkout.mdx), and the Docker-free `go run ./outbox-inbox` (`examples/basics/outbox-inbox`) sample instead.
:::

After completing this tutorial, you will see a real multi-tenant panGOlin system running end to end:

```text
[Terminal 3: Your terminal (PowerShell / Bash)]
   ├─ 1. Log in to local demo IdP (18180) to get an RS256 JWT for alice@tenant-a
   ├─ 2. Call Bookstore API (18181) with the Token to create a book
   │       └─▶ [Terminal 1: API (role pangolin_app, protected by RLS)]
   │             Writes books table + Outbox event in one tx ──Commit─▶ Returns HTTP 201
   ├─ 3. Attempt cross-tenant read with X-Tenant-ID: tenant-b ──▶ Blocked with HTTP 403!
   └─ 4. [Terminal 2: Background Worker (role pangolin_worker)]
           Claims Outbox ──▶ Publishes to NATS (14322) ──▶ Updates read projection!
```

---

## Prerequisites

- Complete [Your First Application](../getting-started/quickstart.mdx) and clone the `v0.11.1` repository (`git clone --branch v0.11.1 https://github.com/pangolin-framework/pangolin.git`).
- **Docker Desktop** (or a working Docker Linux Engine) with Docker Compose.
- **Terminal**: **PowerShell** on Windows (PowerShell 7 `pwsh` recommended); **Bash** and `curl` on Linux/macOS (selecting a tab once syncs across the page).
- Make sure these 4 loopback ports are free on your machine: `15542` (PostgreSQL), `14322` (NATS), `18180` (Demo IdP), and `18181` (Bookstore API).

> **Environment variable scope**: Environment variable settings apply only to the **current terminal window**. Set the listed variables separately in each of the three terminals.

---

## 1. Prepare Demo Services

From the **`pangolin` repository root**, run:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pwsh ./examples/bookstore/scripts/demo.ps1 up
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. Build the local demo IdP binary (matching container CPU architecture)
mkdir -p artifacts
GOOS=linux GOARCH="$(go env GOARCH)" CGO_ENABLED=0 \
  go build -o artifacts/test-idp ./internal/testkit/cmd/idp

# 2. Start isolated PostgreSQL, NATS, and demo IdP, and wait for health checks
PANGOLIN_M1_PG_PORT=15542 PANGOLIN_M1_NATS_PORT=14322 PANGOLIN_M1_IDP_PORT=18180 \
  docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml \
  up -d --build --wait --wait-timeout 60

# 3. Initialize tables as pangolin_owner if pangolin.books does not exist yet
EXISTS=$(docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml \
  exec -T postgres psql -v ON_ERROR_STOP=1 -U pangolin_bootstrap -d pangolin_m0 \
  -tAc "SELECT to_regclass('pangolin.books') IS NOT NULL")
if [ "$EXISTS" != "t" ]; then
  { printf 'BEGIN; SET LOCAL ROLE pangolin_owner;\n'; cat examples/bookstore/infrastructure/sql/schema.sql; printf '\nCOMMIT;\n'; } | \
    docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml \
    exec -T postgres psql -v ON_ERROR_STOP=1 -U pangolin_bootstrap -d pangolin_m0
fi

# 4. Provision the demo NATS JetStream stream
(cd examples/basics && PANGOLIN_NATS_URL=nats://127.0.0.1:14322 go run ./jetstream -provision)
```

</TabItem>
</Tabs>

This sets up an isolated PostgreSQL instance, NATS JetStream, and a local demo IdP for this tutorial, and initializes the `books` schema and event stream (the Windows script prints `Bookstore services are ready` on completion).

> **Local tutorial use only**: The demo IdP lets you mint test tokens for any `subject`/`tenant_id`, and the demo passwords are strictly for local isolated environments. Never use them in production.

---

## 2. Terminal 1: Start the Bookstore API

Still in the `pangolin` root directory, start the API (notice it connects with the least-privileged, RLS-restricted **`pangolin_app`** role):

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:PANGOLIN_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_ISSUER = 'http://127.0.0.1:18180'
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
export PANGOLIN_DSN='postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
export PANGOLIN_ISSUER='http://127.0.0.1:18180'
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181
```

</TabItem>
</Tabs>

The API listens on `http://127.0.0.1:18181`. **Keep this terminal open** and open a second terminal.

---

## 3. Terminal 2: Start the Standalone Background Worker

Change to the `pangolin` root directory in the second terminal and start the background worker using the separate **`pangolin_worker`** role:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:PANGOLIN_DSN = 'postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_NATS_URL = 'nats://127.0.0.1:14322'
$env:PANGOLIN_NATS_STREAM = 'BOOKSTORE_DEMO'
$env:PANGOLIN_NATS_SUBJECT = 'bookstore.demo.book_created'
$env:PANGOLIN_WORKER_TENANTS = 'tenant-a,tenant-b'
go run ./examples/bookstore/cmd/worker
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
export PANGOLIN_DSN='postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
export PANGOLIN_NATS_URL='nats://127.0.0.1:14322'
export PANGOLIN_NATS_STREAM='BOOKSTORE_DEMO'
export PANGOLIN_NATS_SUBJECT='bookstore.demo.book_created'
export PANGOLIN_WORKER_TENANTS='tenant-a,tenant-b'
go run ./examples/bookstore/cmd/worker
```

</TabItem>
</Tabs>

**Why separate the API and Worker into two processes with different DB roles?**
This demonstrates panGOlin's least-privilege separation: the API role is focused on RLS-scoped online reads and writes, while the Worker role delivers committed Outbox events in the background and updates read models — preventing resource contention and allowing independent horizontal scaling. Keep this terminal open as well, and open a third terminal.

---

## 4. Terminal 3: Obtain an RS256 Token

In the third terminal, request a JWT for `alice` (in `tenant-a`) from the local demo IdP:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$identity = @{ subject = 'alice'; tenant_id = 'tenant-a' } | ConvertTo-Json
$login = Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18180/token `
  -ContentType application/json -Body $identity
$headers = @{ Authorization = "Bearer $($login.access_token)" }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
TOKEN=$(curl -fsS -X POST http://127.0.0.1:18180/token \
  -H 'Content-Type: application/json' \
  -d '{"subject":"alice","tenant_id":"tenant-a"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')
```

</TabItem>
</Tabs>

> Local demo tokens expire after **5 minutes**; if you later receive `401`, rerun this snippet to mint a fresh token.

---

## 5. Create and Read Back a Book

**In the same third terminal** (keeping the token variable), create a new book and immediately query it:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$bookId = [guid]::NewGuid().ToString()
$body = @{ id = $bookId; title = 'My first panGOlin book' } | ConvertTo-Json
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18181/books `
  -Headers $headers -ContentType application/json -Body $body
Invoke-RestMethod -Uri "http://127.0.0.1:18181/books/$bookId" -Headers $headers
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
BOOK_ID="$(uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid)"
curl -fsS -X POST http://127.0.0.1:18181/books \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"id\":\"$BOOK_ID\",\"title\":\"My first panGOlin book\"}"
echo
curl -fsS "http://127.0.0.1:18181/books/$BOOK_ID" \
  -H "Authorization: Bearer $TOKEN"
echo
```

</TabItem>
</Tabs>

You will see the matching `id`, `title`, and `version: 1` returned (HTTP **201** on create, **200** on read). The key guarantee behind the scenes is that **the API sends the 201 response only after PostgreSQL confirms the book and the Outbox event committed in the same transaction**, while the Worker in Terminal 2 automatically dispatches the event to NATS and projects it.

---

## 6. Test Cross-Tenant Access (Verify Security Isolation)

Using `alice`'s valid `tenant-a` token, spoof `X-Tenant-ID: tenant-b` in the request header to attempt a cross-tenant read:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$wrongTenant = @{
  Authorization = "Bearer $($login.access_token)"
  'X-Tenant-ID' = 'tenant-b'
}
try {
  Invoke-RestMethod -Uri "http://127.0.0.1:18181/books/$bookId" -Headers $wrongTenant
} catch {
  [int]$_.Exception.Response.StatusCode
}
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
curl -s -o /dev/null -w '%{http_code}\n' \
  "http://127.0.0.1:18181/books/$BOOK_ID" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'X-Tenant-ID: tenant-b'
```

</TabItem>
</Tabs>

Expected output: **`403`**. This proves panGOlin's core rule: **HTTP headers are always untrusted candidate hints and can never grant access to another tenant**.

---

## 7. Read the Source Code: Suggested Reading Path

After running the demo, the fastest way to learn the internals is to trace the request path across these 5 files in `examples/bookstore` (read them in order):

1. **`examples/bookstore/domain/book.go`**: see how pure Go domain models enforce title validation and invariants inside the Domain layer with zero external dependencies.
2. **`examples/bookstore/application/books.go`**: see how `Books.Create` and `Books.Get` use **`application.CommandResult` / `QueryResult`** to keep "save book" and "write Outbox event" inside one atomic transaction.
3. **`examples/bookstore/infrastructure/`**: see how repositories obtain the controlled executor from UOW without calling `Begin` directly.
4. **`examples/bookstore/transport/http/books.go`**: see how the HTTP handler chains JWT authentication, Tenant resolution, and DTO decoding into a safe pipeline.
5. **`examples/bookstore/bootstrap/`**: see how all components are wired together into a panGOlin Module at startup.

Try editing the title length validation in `domain/book.go`, restarting the API, and observing the `422 VALIDATION_FAILED` error response!

---

## 8. Finish and Stop Services

Press `Ctrl+C` in the API and Worker terminals (watch the graceful shutdown logs), then shut down the demo containers from the `pangolin` root directory:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pwsh ./examples/bookstore/scripts/demo.ps1 down
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml down
```

</TabItem>
</Tabs>

This command stops only this tutorial's containers while preserving book data for your next run. If you plan to continue directly to the **[Transaction Propagation Tutorial](transactions.mdx)**, you can leave the database running.

If you hit port conflicts or token failures, check **[Troubleshooting](../reference/troubleshooting.md)**; full endpoints and error codes are documented in **[Bookstore HTTP API Reference](../reference/bookstore-api.md)**.
