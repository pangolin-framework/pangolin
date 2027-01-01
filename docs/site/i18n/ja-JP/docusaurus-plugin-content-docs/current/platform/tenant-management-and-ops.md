---
title: テナント管理と運用コントロールプレーン HTTP アダプタ
sidebar_label: テナントと運用制御
description: modules/tenantmanagement、events/http、platform/jobs/http による Host 専用テナント管理、DLQ バッチ再送、Cron 制御エンドポイント。
---

# テナント管理と運用コントロールプレーン HTTP アダプタ

v0.11.0 では、Host 専用テナント管理 `modules/tenantmanagement`（マイグレーション `4960011`）と、管理向けセキュリティヘッダ・RFC 9457 `application/problem+json` エラーを備えた 3 つの HTTP アダプタを提供します。

## 1. Host テナント管理（`modules/tenantmanagement` / `http`）

- Host コンテキスト限定（非 Host は `403 HOST_ONLY`）、UUID 形式名の拒否、論理削除時の `normalized_name` 予約保持によるハイジャック防止を強制します。
- 専用 DSN は `security/keyring` AES-256-GCM で暗号化し、`Tenant.DSNCiphertext` は `json:"-"` のため応答に一切露出しません。
- コミット後に `uow.OnCompleted` で正負キャッシュを無効化します。

| エンドポイント | 権限 | UOW |
|---|---|---|
| `POST /tenants` | `tenantmanagement.write` | `uow.ReadWrite` |
| `GET /tenants/{idOrName}` | `tenantmanagement.read` | Read |
| `PATCH /tenants/{id}/name` | `tenantmanagement.write` | `uow.ReadWrite` |
| `POST /tenants/{id}/suspend` | `tenantmanagement.write` | `uow.ReadWrite` |
| `DELETE /tenants/{id}` | `tenantmanagement.write` | `uow.ReadWrite` |
| `POST /tenants/{id}/dsn` | `tenantmanagement.write` | `uow.ReadWrite` |

## 2. Outbox / Inbox コントロールプレーン（`events/http`）

`modules/*` を一切 import しません。

- `GET /events/queues/{queue}/stats`（`events.queue.read`）
- `GET /events/queues/{queue}/dead`（`events.queue.read`）
- `POST /events/queues/{queue}/dead/replay`（`events.queue.replay`、`uow.ReadWrite` 内でバッチ再送と必須監査を実行）

## 3. ジョブ・Cron コントロールプレーン（`platform/jobs/http`）

マイグレーション `4960012` と組み合わせて Cron の一時停止・再開・手動実行を制御します。`CronStore` 未設定時は `/jobs/cron*` が `501 NOT_IMPLEMENTED` を返します。

- `GET /jobs/stats`（`jobs.read`）
- `POST /jobs/dead/replay`（`jobs.replay`、`uow.ReadWrite` + 監査）
- `POST /jobs/{id}/cancel`（`jobs.cancel`、`uow.ReadWrite` + 監査）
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
