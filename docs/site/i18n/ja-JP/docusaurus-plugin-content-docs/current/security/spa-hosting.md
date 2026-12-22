---
title: 組み込み SPA 配信（SPAHandler）
sidebar_label: 組み込み SPA
description: embed.FS または kernel/vfs.Overlay と transport/http.NewSPAHandler を組み合わせ、React / Vue / Svelte の SPA を単一 Go バイナリで安全に配信します。
---

> **アーキテクチャ上の位置づけ**：`Nginx / Cloudflare / Ingress → ClientResolver → SecurityHeaders →` **`[ API Router / SPAHandler ]`**
>
> **前提のおすすめ**：先に[リバースプロキシ信頼解決とセキュリティヘッダー](http-hardening.md)、[HTTP リクエストパイプラインと Endpoints](http-and-audit.md)、[モジュール資産オーバーレイ（`kernel/vfs`）](../fundamentals/vfs.md)をお読みください。

:::tip[New in v0.3.0]
`SPAHandler` は **v0.3.0** で `transport/http` に追加された組み込みフロントエンド配信機能です（外部依存ゼロ）。
:::

## 1. 組み込み SPA 配信（`SPAHandler`）

React / Vue / Svelte の SPA を `embed.FS` または `kernel/vfs.Overlay` 経由で単一 Go バイナリから配信するには `transport.NewSPAHandler` を使います：
- **API 境界の厳格分離**：`APIPrefixes`（`/api/`・`/livez` 等）配下の未存在パスは必ず **404** を返し、`index.html` を誤返却しません。
- **キャッシュ最適化**：`ImmutablePrefixes`（`/assets/`）へは `Cache-Control: public, max-age=31536000, immutable`、`index.html` へは `Cache-Control: no-cache` + `ETag`（`304 Not Modified`）を返します。
- **パストラバーサル防御**：`..` を含む不正パスを自動遮断します。

---

## 2. 完全な組み立て例

```go title="SPAHandler・SecurityHeaders・ClientResolver の連結 ✅"
package main

import (
	"io/fs"
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildSPAHTTPHandler(
	apiHandler http.Handler,
	adminHandler http.Handler,
	frontendFS fs.FS, // embed.FS または *kernel/vfs.Overlay
) (http.Handler, error) {
	// 1. 信頼する内部プロキシ / Load Balancer の CIDR を設定
	resolver, err := transport.NewClientResolver(transport.ProxyConfig{
		TrustedCIDRs: []string{"10.0.0.0/8", "127.0.0.1/32"},
	})
	if err != nil {
		return nil, err
	}

	// 2. 組み込み SPA ハンドラーを作成
	spa, err := transport.NewSPAHandler(transport.SPAConfig{
		FS:                frontendFS,
		IndexFile:         "index.html",
		APIPrefixes:       []string{"/api/", "/admin/", "/livez", "/readyz"},
		ImmutablePrefixes: []string{"/assets/"},
	})
	if err != nil {
		return nil, err
	}

	// 3. ルートをマウント：管理 API には AdminSecurityHeadersConfig（Cache-Control: no-store）を適用
	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/admin/", transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(adminHandler))
	mux.Handle("/", spa)

	// 4. 外側に標準 SecurityHeaders と ClientResolver を適用
	h := transport.SecurityHeaders(transport.DefaultSecurityHeadersConfig())(mux)
	h = transport.ClientMiddleware(resolver)(h)
	return h, nil
}
```

---

## 3. よくある落とし穴

- **❌ 落とし穴：`SPAHandler.APIPrefixes` にバックエンド接頭辞を入れ忘れる**
  `/api/` を入れ忘れると存在しない API パスに `200 OK` + `index.html` が返り、フロントエンドの JSON パースエラーの原因になります。

## 次のステップ

- 信頼済みプロキシ解決とセキュリティヘッダー設定は **[リバースプロキシ信頼解決とセキュリティヘッダー](http-hardening.md)** を参照してください。
- 外部 API のバージョン管理・非推奨ヘッダー・OpenAPI 配信を設計するなら **[API バージョニングと OpenAPI](api-versioning.md)** へ進みましょう。
