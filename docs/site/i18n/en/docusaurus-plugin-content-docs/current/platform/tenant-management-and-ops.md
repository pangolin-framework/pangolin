---
title: Tenant Management & Ops Control-Plane HTTP Adapters
sidebar_label: Tenant & Ops Control
description: Expose Host-only tenant lifecycle management, DLQ batch replay, and Cron controls using modules/tenantmanagement, events/http, and platform/jobs/http.
---

# Tenant Management & Ops Control-Plane HTTP Adapters

v0.11.0 delivers Host-only tenant lifecycle management in `modules/tenantmanagement` (migration `4960011`) and three HTTP control-plane adapters wrapped with admin security headers and RFC 9457 `application/problem+json` errors.

## 1. Host Tenant Management (`modules/tenantmanagement` & `http`)

- Restricted to Host contexts (`403 HOST_ONLY` otherwise), rejects UUID-shaped names, and retains `normalized_name` on soft delete to prevent hijack attacks.
- Encrypts dedicated DSNs with `security/keyring` AES-256-GCM; `Tenant.DSNCiphertext` carries `json:"-"` so secrets never appear in JSON responses.
- Invalidates positive and negative caches post-commit via `uow.OnCompleted`.

| Route | Permission | UOW |
|---|---|---|
| `POST /tenants` | `tenantmanagement.write` | `uow.ReadWrite` |
| `GET /tenants/{idOrName}` | `tenantmanagement.read` | Read |
| `PATCH /tenants/{id}/name` | `tenantmanagement.write` | `uow.ReadWrite` |
| `POST /tenants/{id}/suspend` | `tenantmanagement.write` | `uow.ReadWrite` |
| `DELETE /tenants/{id}` | `tenantmanagement.write` | `uow.ReadWrite` |
| `POST /tenants/{id}/dsn` | `tenantmanagement.write` | `uow.ReadWrite` |

## 2. Outbox / Inbox Control Plane (`events/http`)

Imports zero `modules/*` packages:

- `GET /events/queues/{queue}/stats` (`events.queue.read`)
- `GET /events/queues/{queue}/dead` (`events.queue.read`)
- `POST /events/queues/{queue}/dead/replay` (`events.queue.replay`, runs inside `uow.ReadWrite` with mandatory `platform/audit`)

## 3. Jobs & Cron Control Plane (`platform/jobs/http`)

Pairs with migration `4960012` for cross-instance Cron pause/resume/trigger. When `CronStore` is `nil`, `/jobs/cron*` returns `501 NOT_IMPLEMENTED`:

- `GET /jobs/stats` (`jobs.read`)
- `POST /jobs/dead/replay` (`jobs.replay`, `uow.ReadWrite` + audit)
- `POST /jobs/{id}/cancel` (`jobs.cancel`, `uow.ReadWrite` + audit)
- `GET /jobs/cron` (`jobs.cron.read`)
- `POST /jobs/cron/{name}/{pause,resume,trigger}` (`jobs.cron.manage`)

```go
package example

import (
	evdb "github.com/pangolin-framework/pangolin/events/database"
	evhttp "github.com/pangolin-framework/pangolin/events/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func mountEventsAdmin(st *evdb.Store, mgr uow.UnitOfWorkManager, auth policy.Authorizer) (*evhttp.Handler, error) {
	return evhttp.NewHandler(st, mgr, auth)
}
```
