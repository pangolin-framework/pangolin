---
title: Bookstore HTTP API Reference
sidebar_label: Bookstore API
description: Endpoint specifications, JSON payloads, tenant header rules, and RFC 9457 Problem Details error code handling for the built-in Bookstore sample API.
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **Scope Note**: This page documents the framework repository's built-in **`examples/bookstore`** API (creation returns **201** and includes a `version` field). If you are using a CLI-generated standalone project (creation and reads both return **200** with `id`/`title` only), see the **[pangolin CLI Reference](cli.md)** and **[Build Your Own Bookstore with the CLI](../tutorials/generated-bookstore.md)**.

Except for the `/readyz` health check, every endpoint requires a valid `Authorization: Bearer <access_token>` header (see the [Bookstore Tutorial](../tutorials/bookstore.md) for obtaining tokens).

---

## 1. Endpoints

| Method & Path | Success Status | Description |
|---|---|---|
| `GET /readyz` | `204 No Content` | Checks whether the API and database are ready; returns `503` if not ready or dependencies fail |
| `POST /books` | `201 Created` | Creates a book; **returns only after database commit (including Outbox) is confirmed** |
| `GET /books/{id}` | `200 OK` | Fetches a single book within the current trusted tenant |

---

## 2. Request and Response Formats

### `POST /books` Request Body
- Maximum size **1 MiB**; strictly rejects unknown fields and trailing/concatenated JSON documents.
- `id` may be client-generated (helpful for reconciliation); `title` must be non-blank and at most **200 bytes**.

```json
{"id": "client-generated-id", "title": "My first panGOlin book"}
```

### `POST /books` (201) and `GET /books/{id}` (200) Success Response

```json
{"id": "client-generated-id", "title": "My first panGOlin book", "version": 1}
```

### Quick Request Examples

After obtaining a local demo token (see the [Bookstore Tutorial](../tutorials/bookstore.md)), you can call the API directly from your terminal:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Check API health status (expects HTTP 204)
(Invoke-WebRequest http://127.0.0.1:18181/readyz).StatusCode

# Create and read a book (first set $headers = @{ Authorization = "Bearer <access_token>" })
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18181/books `
  -Headers $headers -ContentType application/json `
  -Body '{"id":"book-1","title":"My first panGOlin book"}'
Invoke-RestMethod -Uri http://127.0.0.1:18181/books/book-1 -Headers $headers
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Check API health status (expects HTTP 204)
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18181/readyz

# Create and read a book (first set TOKEN='<access_token>')
curl -fsS -X POST http://127.0.0.1:18181/books \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"id":"book-1","title":"My first panGOlin book"}'
echo
curl -fsS http://127.0.0.1:18181/books/book-1 \
  -H "Authorization: Bearer $TOKEN"
echo
```

</TabItem>
</Tabs>

---

## 3. Tenant and Scope Candidate Header Rules

| Header | Rule & Security Behavior |
|---|---|
| `X-Tenant-ID` | Optional candidate tenant; defaults to the JWT `tenant_id` claim when omitted. If it mismatches the verified identity, the API immediately returns **`403`**. |
| `X-Scope-Kind` | Default Bookstore only accepts `tenant`; any other kind returns **`400 SCOPE_KIND_UNSUPPORTED`** (never silently coerced to `tenant`). |
| `X-Scope-ID` | Must equal the trusted tenant ID; otherwise rejected. |

---

## 4. Error Response Format (Problem Details) and Client Handling

All error responses use `Content-Type: application/problem+json` and automatically mask internal SQL and stack trace details:

```json
{
  "type": "about:blank",
  "title": "Unauthorized",
  "status": 401,
  "detail": "Unauthorized",
  "instance": "/books",
  "traceId": "",
  "code": "UNAUTHENTICATED"
}
```

| HTTP Status | Error Code (`code`) | Cause & Recommended Client Action |
|---|---|---|
| `400` | `MALFORMED_REQUEST` | Malformed JSON, body exceeds 1 MiB, or unknown fields present -> Fix the request payload |
| `400` | `SCOPE_KIND_UNSUPPORTED` | Passed a scope kind not enabled in the default Bookstore -> Use `tenant` or switch to the organization profile |
| `401` | `UNAUTHENTICATED` | Missing token, signature verification failed, or 5-minute TTL expired -> Re-authenticate with the IdP for a fresh token |
| `403` | `PERMISSION_DENIED` | Cross-tenant access attempt or missing required permission -> Verify `X-Tenant-ID` and the active identity |
| `404` | `NOT_FOUND` | Book does not exist (or belongs to another tenant) -> Verify `id` and current tenant |
| `409` | `CONFLICT` | Duplicate `id` creation or optimistic version conflict -> Inspect existing resource or use a new `id` |
| `422` | `VALIDATION_FAILED` | Blank title or exceeds 200 bytes -> Fix domain fields |
| `503` | `DEPENDENCY_UNAVAILABLE` | Application not yet ready or database temporarily unreachable -> Retry with backoff |
| `503` | `UOW_COMMIT_UNKNOWN` | **Commit outcome unknown** (response includes `outcome: "unknown"` and `operationId`) -> **Never retry with a new ID!** Query with the pre-sent book `id` to reconcile (note: a single empty query does not prove the original operation rolled back; `operationId` itself grants no query permission) |

Unclassified internal errors uniformly return `500` / `INTERNAL`.
