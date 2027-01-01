---
title: 租戶生命週期管理與維運控制面 HTTP 配接層
sidebar_label: 租戶與維運控制面
description: 使用 modules/tenantmanagement、events/http 與 platform/jobs/http 安全暴露 Host 租戶管理、DLQ 批次重放與 Cron 控制端點。
---

# 租戶生命週期管理與維運控制面 HTTP 配接層

v0.11.0 提供 Host 專屬租戶主檔服務 `modules/tenantmanagement`（遷移 `4960011`），以及三組套用管理端安全標頭與 RFC 9457 錯誤格式的 HTTP 控制面配接器。

## 1. Host 租戶管理（`modules/tenantmanagement` 與 `http`）

- 僅限 Host 情境呼叫（非 Host 回傳 `403 HOST_ONLY`），拒絕 UUID 形式租戶名稱，軟刪除時永久保留 `normalized_name` 防止子網域／連結劫持。
- 專屬 DSN 以 `security/keyring` AES-256-GCM 加密儲存，`Tenant.DSNCiphertext` 標記 `json:"-"`，任何回應絕不洩漏密文或明文 DSN。
- 變更提交後透過 `uow.OnCompleted` 清除正負快取。

| HTTP 端點 | 權限碼 | 交易模式 |
|---|---|---|
| `POST /tenants` | `tenantmanagement.write` | `uow.ReadWrite` |
| `GET /tenants/{idOrName}` | `tenantmanagement.read` | Read |
| `PATCH /tenants/{id}/name` | `tenantmanagement.write` | `uow.ReadWrite` |
| `POST /tenants/{id}/suspend` | `tenantmanagement.write` | `uow.ReadWrite` |
| `DELETE /tenants/{id}` | `tenantmanagement.write` | `uow.ReadWrite` |
| `POST /tenants/{id}/dsn` | `tenantmanagement.write` | `uow.ReadWrite` |

## 2. Outbox / Inbox 維運控制面（`events/http`）

此套件不依賴任何 `modules/*` 套件：

- `GET /events/queues/{queue}/stats`（`events.queue.read`）
- `GET /events/queues/{queue}/dead`（`events.queue.read`）
- `POST /events/queues/{queue}/dead/replay`（`events.queue.replay`，於 `uow.ReadWrite` 內執行批次重放並強制寫入 `platform/audit`）

## 3. 背景工作與 Cron 控制面（`platform/jobs/http`）

搭配遷移 `4960012` 支援跨實例暫停、恢復與手動觸發 Cron 排程；未注入 `CronStore` 時 `/jobs/cron*` 回傳 `501 NOT_IMPLEMENTED`：

- `GET /jobs/stats`（`jobs.read`）
- `POST /jobs/dead/replay`（`jobs.replay`，`uow.ReadWrite` + 稽核）
- `POST /jobs/{id}/cancel`（`jobs.cancel`，`uow.ReadWrite` + 稽核）
- `GET /jobs/cron`（`jobs.cron.read`）
- `POST /jobs/cron/{name}/{pause,resume,trigger}`（`jobs.cron.manage`）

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
