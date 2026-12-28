---
title: 制限付き共有リンク（modules/sharelink）
sidebar_label: 制限付き共有リンク
description: 単一リソースと AllowedActions に紐付けたハッシュのみ保存の共有リンク。AllowAnonymous・TTL・原子的 MaxUses 上限・即時 Revoke・AuditSink 監査に対応します。
---

> **関連ページ**：テナント送信 Webhook（`modules/webhook`）は **[Outbound Webhooks](../platform/webhooks-and-sharelinks.md)** を参照してください。マイグレーションのデプロイ手順は **[デプロイマイグレーション](../data/migrations.md)** をご覧ください。

:::tip[New in v0.4.0]
`v0.4.0` では `modules/sharelink`（マイグレーション `4700007_sharelink.sql`）を追加し、PostgreSQL（`FORCE RLS`）・MySQL 8.4・SQLite に対応しました。
:::

## スコープ付き共有リンク（`modules/sharelink`）

所有者は単一リソース `(TenantID, ScopeKind, ScopeID, ResourceType, ResourceID, AllowedActions)` に対して制限付き共有リンクを発行できます：

- **ハッシュのみ保存**：DB には SHA-256 `TokenHash` のみを保存し、生トークンは発行時に 1 回だけ返却します。
- **厳格なアクセス制御**：`AllowAnonymous`（匿名許可／要ログイン）、有効期限 `TTL`、原子的回数上限 `MaxUses`（`used_count < max_uses`）、即時 `Revoke` および `AuditSink` 監査ログに対応します。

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

## 次のステップ

- **[Outbound Webhooks](../platform/webhooks-and-sharelinks.md)**：テナント送信 Webhook の購読、二重シークレットローテーション、ダイアル時 SSRF 防御を設定します。
- **[デプロイマイグレーション](../data/migrations.md)**：`4700007_sharelink.sql` を含む 3DB マイグレーション手順を確認します。
