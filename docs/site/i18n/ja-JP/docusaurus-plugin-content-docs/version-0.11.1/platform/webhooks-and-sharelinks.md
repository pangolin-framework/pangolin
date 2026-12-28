---
title: Outbound Webhooks（送信 Webhook）
sidebar_label: Outbound Webhooks
description: Standard Webhooks 二重シークレットローテーション、ダイアル時 SSRF 防御、単一トランザクションのリース付きサーキットブレーカーを備えたテナント送信 Webhook。
---

> **関連ページ**：スコープ付き共有リンク（`modules/sharelink`）は **[制限付き共有リンク](../security/share-links.md)** へ分離されました。

:::tip[New in v0.4.0]
`v0.4.0` では `modules/webhook`（マイグレーション `4700006_webhook.sql`）を追加し、PostgreSQL（`FORCE RLS`）・MySQL 8.4・SQLite に対応しました。
:::

## Outbound Webhooks（`modules/webhook`）

- **宣言的イベントカタログと OpenAPI 3.1**：`webhook.EventRegistry` でイベントと JSON Schema を宣言し、`OpenAPIWebhooks()` で OpenAPI 3.1 `webhooks` に出力します。
- **Standard Webhooks 署名と二重シークレット重複ローテーション**：`webhook-id`・`webhook-timestamp`・`webhook-signature`（`v1,<base64>`）を付与し、`RotateSecret(ctx, subID, gracePeriod)` の猶予期間中は新旧両方の署名を同時出力します。シークレットは `security/keyring` で暗号化保存でき、受信側検証ヘルパー `webhook.VerifySignature` を同梱しています。
- **ダイアル時 SSRF 防御と単一トランザクションのリース付きサーキットブレーカー**：`NewSSRFProtectedClient` が TCP 接続時に解決済み IP を検証して Loopback・RFC1918・CGNAT・Link-Local／メタデータ IP・リダイレクトを遮断します。指数バックオフ再試行に加え、`v0.8.0` 以降は単一トランザクションの `Store.FinalizeDelivery` 内で `lease_until > now` を厳格検証しつつ配信結果と連続失敗サーキットブレーカーを原子更新（MySQL キュー走査は短期 `READ COMMITTED` を使用）し、`PruneExpiredDeliveries` による保持期限整理に対応します。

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

## 次のステップ

- **[制限付き共有リンク](../security/share-links.md)**：ハッシュのみを保存し、原子的回数上限と即時失効を備えた単一リソース向け共有リンクを発行します。
