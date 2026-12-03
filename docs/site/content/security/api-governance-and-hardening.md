---
title: API 版本控管、HTTP 安全強化與單租戶預設
description: 設定可信反向代理 ClientResolver、安全標頭與嵌入式 SPA 伺服，啟用單租戶 Host-Only Preset，並在同一服務並存多個 API 版本與 OpenAPI 分組。
---

:::tip[New in v0.3.0]
本頁涵蓋 **v0.3.0** 新增的 `transport/http` 安全強化（反向代理信任、安全標頭、嵌入式 SPA）、`tenancy.SingleTenant` 單租戶預設，以及 `transport/http.VersionedRouter` 與 OpenAPI 版本分組。
:::

## 1. 反向代理信任（`ClientResolver`）、安全標頭與嵌入式 SPA

### 可信反向代理與不可偽造 Client IP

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

- `ClientResolver` 僅在連線來自 `TrustedCIDRs` 時由右至左剝離 `X-Forwarded-For`（備援 `X-Real-IP`），產出不可偽造的 `ClientInfo`（含 `IP` 與 `Trusted` 旗標，存入 package-private `ambient.Var` 供 Session、限流與稽核讀取）。
- `SecurityHeaders` 預設提供 `DefaultSecurityHeadersConfig()`（strict CSP、`nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy`、HTTPS HSTS）與管理端專用的 `AdminSecurityHeadersConfig()`（加上 `Cache-Control: no-store` 與 `Pragma: no-cache`）。
- `SPAHandler` 建於 `io/fs.FS`（可直接接 `*kernel/vfs.Overlay`）之上，提供 History API fallback、`index.html` `no-cache` + ETag（`304`）、雜湊靜態檔 `immutable` 快取、路徑遍歷防護，並嚴格對 `APIPrefixes` 回傳 `404`。

---

## 2. 單租戶模式預設（Single-Tenant / Host-Only Preset）

針對無多租戶需求的單組織或自架系統，`tenancy.NewSingleTenant` 與 `transport/http.WithSingleTenant` 自動綁定固定 `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}`：

- 省去每條路由解析 Tenant Hint 的組裝樣板，同時**維持與多租戶完全一致的資料表 Schema**，保留日後無痛升級多租戶的路徑。
- 若請求憑證或標頭攜帶外來租戶 ID，仍採 fail-closed 立即拒絕。

---

## 3. API 版本控管與 OpenAPI 分組

`transport/http.VersionedRouter` 讓同一服務同時提供多個並存 API 版本（例如 `/api/v1` 與 `/api/v2`），且不影響 `/livez`、`/readyz` 等未版本化框架內建端點：

- **棄用與退場日回報**：支援群組級與單一路由級 RFC 9745 `Deprecation`、RFC 8594 `Sunset` 與 `Link`（`rel="successor-version"`）標準 Header。
- **OpenAPI 依版本分組**：`OpenAPIDocuments`／`OpenAPIHandler` 可依版本輸出獨立文件；CLI 亦擴充多版本生成參數：

```bash
pangolin generate openapi \
  --versions v1,v2 \
  --deprecated v1 \
  --sunset v1=2027-06-30T00:00:00Z \
  --out-dir api/openapi
```
