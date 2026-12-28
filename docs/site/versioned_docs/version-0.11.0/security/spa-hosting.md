---
title: 嵌入式 SPA 靜態伺服（SPAHandler）
sidebar_label: 嵌入式 SPA 託管
description: 使用 transport/http.NewSPAHandler 搭配 embed.FS 或 kernel/vfs.Overlay，將 React / Vue / Svelte 單頁應用安全打包進單一 Go 執行檔。
---

> **你在架構中的位置**：`Nginx / Cloudflare / Ingress → ClientResolver → SecurityHeaders →` **`[ API Router / SPAHandler ]`**
>
> **前置建議**：先閱讀[反向代理信任與安全標頭](http-hardening.md)、[HTTP 請求管線與 Endpoints](http-and-audit.md)與[模組資源疊層（`kernel/vfs`）](../fundamentals/vfs.md)。

:::tip[New in v0.3.0]
`SPAHandler` 是 **v0.3.0** 新增於 `transport/http` 的嵌入式前端託管能力，零外部依賴。
:::

## 1. 嵌入式 SPA 靜態伺服（`SPAHandler`）

如果你想把 React / Vue / Svelte 等單頁應用打包進單一 Go 執行檔（透過 `embed.FS` 或 `kernel/vfs.Overlay`）直接與後端 API 一起部署，使用 `transport.NewSPAHandler`：
- **嚴格區分 API 路由**：找不到檔案時，凡符合 `APIPrefixes`（如 `/api/`、`/livez`）的路徑一律回 **404**，絕不誤回 `index.html`。
- **正確的快取策略**：`ImmutablePrefixes`（如 `/assets/` 帶內容雜湊的 JS/CSS）回傳 `Cache-Control: public, max-age=31536000, immutable`；`index.html` 回傳 `Cache-Control: no-cache` 搭配 `ETag`（支援 `If-None-Match` → `304 Not Modified`）。
- **路徑穿越防護**：自動阻擋 `..` 等非法路徑。

---

## 2. 完整組裝範例

```go title="串接 SPAHandler、SecurityHeaders 與 ClientResolver ✅"
package main

import (
	"io/fs"
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildSPAHTTPHandler(
	apiHandler http.Handler,
	adminHandler http.Handler,
	frontendFS fs.FS, // 可傳 embed.FS 或 *kernel/vfs.Overlay
) (http.Handler, error) {
	// 1. 建立可信反向代理設定（只填實際內網代理或 Load Balancer 網段）
	resolver, err := transport.NewClientResolver(transport.ProxyConfig{
		TrustedCIDRs: []string{"10.0.0.0/8", "127.0.0.1/32"},
	})
	if err != nil {
		return nil, err
	}

	// 2. 建立嵌入式 SPA Handler
	spa, err := transport.NewSPAHandler(transport.SPAConfig{
		FS:                frontendFS,
		IndexFile:         "index.html",
		APIPrefixes:       []string{"/api/", "/admin/", "/livez", "/readyz"},
		ImmutablePrefixes: []string{"/assets/"},
	})
	if err != nil {
		return nil, err
	}

	// 3. 掛載路由：管理 API 獨立套用 AdminSecurityHeadersConfig（含 Cache-Control: no-store）
	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/admin/", transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(adminHandler))
	mux.Handle("/", spa)

	// 4. 最外層依序套用一般安全標頭與 ClientResolver
	h := transport.SecurityHeaders(transport.DefaultSecurityHeadersConfig())(mux)
	h = transport.ClientMiddleware(resolver)(h)
	return h, nil
}
```

---

## 3. 常見誤區

- **❌ 誤區：在 `SPAHandler` 忘記把所有後端前綴都放進 `APIPrefixes`**
  若遺漏 `/api/`，前端打錯 API 路徑時會收到 `200 OK` + `index.html`，讓前端解析 JSON 報錯且難以排查。

## 下一步

- 了解可信反向代理與標準／管理端安全標頭設定：**[反向代理信任與安全標頭](http-hardening.md)**。
- 需要為對外 API 規劃版本路徑、棄用 Header 與 OpenAPI 文件？繼續閱讀 **[API 版本控管與 OpenAPI](api-versioning.md)**。
