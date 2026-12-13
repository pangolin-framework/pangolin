---
title: HTTP セキュリティ強化と組み込み SPA（ClientResolver / SecurityHeaders / SPAHandler）
sidebar_label: HTTP セキュリティと SPA
description: transport/http の信頼済みリバースプロキシ解決器（ClientResolver）、標準・管理向けセキュリティヘッダー（SecurityHeaders）、embed.FS や kernel/vfs 対応の組み込み SPA 配信（SPAHandler）の実装方法を解説します。
---

> **アーキテクチャ上の位置づけ**：`Nginx / Cloudflare / Ingress →` **`[ ClientResolver → SecurityHeaders → API Router / SPAHandler ]`** `→ 業務 Endpoints`
>
> **前提のおすすめ**：先に[HTTP エントリーと監査](http-and-audit.md)と[モジュール資産オーバーレイ（`kernel/vfs`）](../fundamentals/vfs.md)をお読みください。

:::tip[New in v0.3.0]
`ClientResolver`・`SecurityHeaders`・`SPAHandler` は **v0.3.0** で `transport/http` に追加された外部境界防御・フロントエンド配信機能です（外部依存ゼロ）。
:::

## 1. 信頼済みリバースプロキシと実クライアント IP（`ClientResolver`）

### なぜ `X-Forwarded-For` の先頭 IP をそのまま使ってはいけないのか？

Nginx・Cloudflare・Kubernetes Ingress 配下で `strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]` を採用すると IP 偽装の脆弱性になります：
- 攻撃者が `X-Forwarded-For: 1.2.3.4` を付けて送信すると、プロキシが末尾に本物の IP を追記して `1.2.3.4, 203.0.113.9` になります。先頭を信じるとログイン制限の回避や監査ログ汚染が可能になります。

`transport/http.ClientResolver` は標準的な **右から左への剥離（Right-to-Left Peeling）** を行います：

```text
着信 RemoteAddr = 10.0.1.5（TrustedCIDRs 内）
X-Forwarded-For = "1.2.3.4 (攻撃者偽装), 203.0.113.9 (本物のクライアント), 10.0.2.8 (内部プロキシ)"
                                                                           ▲
  1. RemoteAddr (10.0.1.5) を確認 → TrustedCIDRs 内のため右から左へ剥離
  2. 右端 10.0.2.8 を確認         → TrustedCIDRs 内のためさらに左へ
  3. 次の 203.0.113.9 を確認      → TrustedCIDRs 外 → 停止！偽装不可能な実 Client IP
  （RemoteAddr 自体が TrustedCIDRs 外なら X-Forwarded-* は一切無視されます！）
```

### 下流ハンドラーでの取得方法

```go title="偽装不可能なクライアント IP と信頼フラグをハンドラー内で取得 ✅"
package main

import (
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func clientIPFromRequest(r *http.Request) (ip string, trustedProxy bool) {
	if ci, ok := transport.ClientFromContext(r.Context()); ok && ci.IP.IsValid() {
		return ci.IP.String(), ci.Trusted
	}
	return r.RemoteAddr, false
}
```

---

## 2. セキュリティヘッダーミドルウェア（`SecurityHeaders`）

| プリセット | 対象ルート | 主なヘッダー |
|---|---|---|
| `transport.DefaultSecurityHeadersConfig()` | 一般 Web ページ・業務 API | `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: strict-origin-when-cross-origin`、基本 `Content-Security-Policy`、`Permissions-Policy`（HTTPS 時は HSTS 自動付与） |
| `transport.AdminSecurityHeadersConfig()` | 管理画面・認証（`/auth/*`）・権限（`/roles/*`）・設定（`/settings/*`）API | 標準ヘッダーに加え **`Cache-Control: no-store`** と **`Referrer-Policy: no-referrer`** を強制し、機密応答のキャッシュを防止 |

---

## 3. 組み込み SPA 配信（`SPAHandler`）

React / Vue / Svelte の SPA を `embed.FS` または `kernel/vfs.Overlay` 経由で単一 Go バイナリから配信するには `transport.NewSPAHandler` を使います：
- **API 境界の厳格分離**：`APIPrefixes`（`/api/`・`/livez` 等）配下の未存在パスは必ず **404** を返し、`index.html` を誤返却しません。
- **キャッシュ最適化**：`ImmutablePrefixes`（`/assets/`）へは `Cache-Control: public, max-age=31536000, immutable`、`index.html` へは `Cache-Control: no-cache` + `ETag`（`304 Not Modified`）を返します。
- **パストラバーサル防御**：`..` を含む不正パスを自動遮断します。

---

## 4. 完全な組み立て例

```go title="ClientResolver・SecurityHeaders・SPAHandler の連結 ✅"
package main

import (
	"io/fs"
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildProductionHTTPHandler(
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

## 5. よくある落とし穴

- **❌ 落とし穴：`TrustedCIDRs` に `0.0.0.0/0` を指定する**
  インターネット上の誰の `X-Forwarded-For` も信じてしまい、IP 偽装防御が完全に無効化されます。必ず実際の内部プロキシ CIDR のみを指定してください。
- **❌ 落とし穴：`SPAHandler.APIPrefixes` にバックエンド接頭辞を入れ忘れる**
  `/api/` を入れ忘れると存在しない API パスに `200 OK` + `index.html` が返り、フロントエンドの JSON パースエラーの原因になります。

## 次のステップ

- 外部 API のバージョン管理・非推奨ヘッダー・OpenAPI 配信を設計するなら **[API バージョニングと OpenAPI](api-versioning.md)** へ進みましょう。
