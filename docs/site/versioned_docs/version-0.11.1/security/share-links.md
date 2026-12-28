---
title: 受限分享碼（modules/sharelink）
sidebar_label: 受限分享碼
description: 綁定單筆資源與允許動作的受限分享碼，僅保存 SHA-256 雜湊並支援 AllowAnonymous、TTL、原子 MaxUses 次數上限、即時 Revoke 與 AuditSink 稽核。
---

> **相關頁面**：租戶對外事件通知（`modules/webhook`）請見 **[Outbound Webhooks](../platform/webhooks-and-sharelinks.md)**；資料庫遷移部署流程請見 **[部署資料庫遷移](../data/migrations.md)**。

:::tip[New in v0.4.0]
`v0.4.0` 新增 `modules/sharelink`（遷移 `4700007_sharelink.sql`），完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite。
:::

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

## 下一步

- **[Outbound Webhooks](../platform/webhooks-and-sharelinks.md)**：設定租戶對外 Webhook 訂閱、雙密鑰輪替與撥號層 SSRF 防護。
- **[部署資料庫遷移](../data/migrations.md)**：了解如何將 `4700007_sharelink.sql` 納入跨三庫遷移流程。
