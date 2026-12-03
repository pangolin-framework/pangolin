---
title: API バージョニング、HTTP セキュリティ強化、単一テナントプリセット
description: 信頼できるリバースプロキシ解決（ClientResolver）、セキュリティヘッダー、組み込み SPA 配信、単一テナントプリセット、複数バージョン OpenAPI ルーティングの設定方法。
---

:::tip[New in v0.3.0]
本ページでは **v0.3.0** で追加された `transport/http` のセキュリティ強化（`ClientResolver`・`SecurityHeaders`・`SPAHandler`）、`tenancy.SingleTenant` プリセット、`VersionedRouter` とバージョン別 OpenAPI 生成を解説します。
:::

## 1. 信頼プロキシ（`ClientResolver`）、セキュリティヘッダー、組み込み SPA

```go
package main

import (
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func wrapHTTP(next http.Handler) (http.Handler, error) {
	resolver, err := transport.NewClientResolver(transport.ProxyConfig{
		TrustedCIDRs: []string{"10.0.0.0/8", "127.0.0.1/32"},
	})
	if err != nil {
		return nil, err
	}
	h := transport.ClientMiddleware(resolver)(next)
	h = transport.SecurityHeaders(transport.DefaultSecurityHeadersConfig())(h)
	return h, nil
}
```

- **`ClientResolver`**：`TrustedCIDRs` からの接続のみ右から左へ `X-Forwarded-For`（フォールバック `X-Real-IP`）を解析し、改ざん不能な `ClientInfo` を `ambient.Var` へ保存します。
- **`SecurityHeaders`**：`DefaultSecurityHeadersConfig()`（strict CSP、`nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy`、HTTPS HSTS）および管理画面向け `AdminSecurityHeadersConfig()`（`Cache-Control: no-store` 追加）を提供。
- **`SPAHandler`**：`io/fs.FS`（`*kernel/vfs.Overlay` 含む）上で History API フォールバック、`index.html` の `no-cache` + ETag（`304`）、ハッシュ済み資産の `immutable` キャッシュ、パストラバーサル防止、`APIPrefixes` の厳格な `404` を提供します。

---

## 2. 単一テナントモード（Single-Tenant / Host-Only Preset）

単一組織やセルフホスト構成向けに、`tenancy.NewSingleTenant` と `transport/http.WithSingleTenant` が固定 `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}` を自動バインドします：

- ルート毎のテナントヒント処理を省きながら、**マルチテナントと同一のスキーマを維持**して将来のスムーズな拡張性を保ちます。
- 外部テナント ID を含む資格情報やヘッダーは引き続き fail-closed で拒否します。

---

## 3. API バージョニングと OpenAPI グループ化

`transport/http.VersionedRouter` により、`/livez`・`/readyz` などのビルトイン経路に影響を与えずに複数 API バージョン（例：`/api/v1`・`/api/v2`）を共存できます：

- **非推奨・終了日ヘッダー**：グループ単位／ルート単位で RFC 9745 `Deprecation`、RFC 8594 `Sunset`、`Link`（`rel="successor-version"`）を返却可能。
- **OpenAPI バージョン別出力**：

```bash
pangolin generate openapi \
  --versions v1,v2 \
  --deprecated v1 \
  --sunset v1=2027-06-30T00:00:00Z \
  --out-dir api/openapi
```
