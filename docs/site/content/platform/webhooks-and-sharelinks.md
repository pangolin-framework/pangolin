---
title: Webhooks 與分享碼（Share Links）
description: 租戶對外 Webhook 訂閱、Standard Webhooks 雙密鑰輪替與 SSRF 防護；資源受限分享碼、原子次數上限與即時撤銷。
---

:::tip[New in v0.4.0]
`v0.4.0` 新增 `modules/webhook`（遷移 `4700006_webhook.sql`）與 `modules/sharelink`（遷移 `4700007_sharelink.sql`），完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite。
:::

## Outbound Webhooks（`modules/webhook`）

- **宣告式事件目錄與 OpenAPI 3.1**：各模組透過 `webhook.EventRegistry` 宣告事件名稱、版本與 JSON Schema，並以 `OpenAPIWebhooks()` 直接匯出至 OpenAPI 3.1 `webhooks` 區段。
- **Standard Webhooks 簽章與雙密鑰重疊輪替**：送出 `webhook-id`、`webhook-timestamp` 與 `webhook-signature`（`v1,<base64>`）；呼叫 `RotateSecret(ctx, subID, gracePeriod)` 後於寬限期內同時簽發新舊兩組簽章，搭配 `security/keyring` 信封加密落地並提供收端 `webhook.VerifySignature` 驗簽工具。
- **撥號層 SSRF 防護與單交易租約熔斷**：`NewSSRFProtectedClient` 於 TCP 撥號當下檢查解析後的 IP，阻斷 Loopback、RFC1918 私網、CGNAT、Link-Local／雲端 Metadata IP 及 HTTP 重導向；失敗採指數退避重試，並自 `v0.8.0` 起於單一交易 `Store.FinalizeDelivery` 內嚴格核對 `lease_until > now` 並原子更新投遞結果與連續失敗熔斷狀態（MySQL 佇列掃描採短交易 `READ COMMITTED`），支援 `PruneExpiredDeliveries` 保留期清理。

```go
package example

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
)

func publishOrder(ctx context.Context, svc *webhook.Service) error {
	if _, err := svc.Publish(ctx, "order.created", json.RawMessage(`{"order_id":"ord-1"}`)); err != nil {
		return err
	}
	_, err := svc.DeliverDue(ctx, 50)
	return err
}

func rotate(ctx context.Context, svc *webhook.Service, subID string) (string, error) {
	_, newSecret, err := svc.RotateSecret(ctx, subID, 24*time.Hour)
	return newSecret, err
}
```

## 受限分享碼（`modules/sharelink`）

擁有者對單筆資源發放受限分享碼（綁定 `(TenantID, ScopeKind, ScopeID, ResourceType, ResourceID, AllowedActions)`）：

- **絕不存明文**：資料庫僅保存 SHA-256 雜湊（`TokenHash`），原始 Token 只在建立當下回傳一次。
- **嚴格存取控制**：可設定 `AllowAnonymous`（匿名或須登入）、效期 `TTL`、最大使用次數 `MaxUses`（資料庫原子遞增 `used_count < max_uses` 防止併發超用）、即時 `Revoke` 與 `AuditSink` 完整稽核。

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

func issueLink(ctx context.Context, svc *sharelink.Service) (string, error) {
	_, rawToken, err := svc.Create(ctx, sharelink.CreateRequest{
		ResourceType:   "invoice",
		ResourceID:     "inv-42",
		AllowedActions: []string{"read", "download"},
		AllowAnonymous: true,
		MaxUses:        5,
		TTL:            48 * time.Hour,
	})
	return rawToken, err
}
```
