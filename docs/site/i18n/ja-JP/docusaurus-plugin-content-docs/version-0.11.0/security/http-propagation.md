---
title: 署名付きサービス間 Context 伝播（transport/http/propagation）
sidebar_label: サービス間 Context 伝播
description: 署名付き X-Pangolin-Context ヘッダ、短命 TTL、呼び出し元許可リストを使ってサービス間で ID・Scope・ロケール・トレース情報を安全に伝播します。
---

> **関連トピック**：マルチサービスガイドから分離されました。テナント別 DB ルーティングについては [テナント別独立 DB とハイブリッドルーティング](../platform/multi-service-and-tenant-db.md) を参照してください。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `transport/http/propagation` を追加し、モジュラーモノリスからマルチサービス構成への段階的移行を支援します。`v0.5.1` では `propagation.Middleware` をデフォルト fail-closed 化し、ヘッダ未設定・重複リクエストを拒否するように修正しました。
:::

## 署名付きサービス間 Context 伝播（`transport/http/propagation`）

サービス分割後、上流サービスは `propagation.NewSigner` と `&propagation.RoundTripper{Base, Signer}` で HTTP クライアントをラップし、現在の `identity`（管理者なりすまし `Actor` 含む）・`scope`・`i18n`・`observability` トレース情報を `security/keyring`（`HS256`／`EdDSA`）で署名した `X-Pangolin-Context` ヘッダとして送信します。下流サービスは `propagation.Middleware`（デフォルトでヘッダ未設定・重複を fail-closed 拒否し、検証後に元ヘッダを除去）で署名・60 秒 TTL・クロックスキュー・呼び出し元許可リストを検証したうえで信頼できるコンテキストを復元します。

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func newInternalClient(ring keyring.KeyRing) (*http.Client, error) {
	signer, err := propagation.NewSigner(
		ring,
		"orders-api",
		propagation.WithPurpose(propagation.PurposePropagation),
	)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &propagation.RoundTripper{
			Base:   http.DefaultTransport,
			Signer: signer,
		},
	}, nil
}
```


---

## アウトバウンド HTTP クライアントと RFC 8693 トークン交換

- **`github.com/pangolin-framework/pangolin/platform/httpclient`**：接続時 SSRF 保護（DNS リバインディング・クラウド Metadata 遮断）、既定リダイレクト拒否（有効時はクロスオリジンで `Authorization` / `Cookie` を除去）、冪等リクエスト限定リトライ（`clock.TimerClock`・`Retry-After` 上限）、ホスト別サーキットブレーカー、`traceparent` 付与、`RedactURL` / `RedactHeaders` を提供します。
- **`github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange`**：外部依存ゼロの RFC 8693 `RoundTripper`。HTTPS 強制・リダイレクト禁止・`SHA-256(subjectToken)` キャッシュと Singleflight・失敗時 Fail-closed・エラーからの機密マスキングを実装しています。
