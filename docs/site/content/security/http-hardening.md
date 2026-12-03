---
title: HTTP 安全強化與嵌入式 SPA（ClientResolver / SecurityHeaders / SPAHandler）
sidebar_label: HTTP 安全強化與 SPA
description: 學習如何正確組裝 panGOlin 的 transport/http 反向代理信任解析器（ClientResolver）、標準與管理端安全標頭（SecurityHeaders），以及搭配 embed.FS 或 kernel/vfs 的單頁應用伺服（SPAHandler）。
---

> **你在架構中的位置**：`Nginx / Cloudflare / Ingress →` **`[ ClientResolver → SecurityHeaders → API Router / SPAHandler ]`** `→ 業務 Endpoints`
>
> **前置建議**：先閱讀[HTTP 入口與安全稽核](http-and-audit.md)與[模組資源疊層（`kernel/vfs`）](../fundamentals/vfs.md)。

:::tip[New in v0.3.0]
`ClientResolver`、`SecurityHeaders` 與 `SPAHandler` 是 **v0.3.0** 新增於 `transport/http` 的對外邊界防護與前端託管能力，零外部依賴。
:::

## 1. 可信反向代理與真實用戶端 IP（`ClientResolver`）

### 為什麼不能直接取 `X-Forwarded-For` 的第一個 IP？

部署在 Nginx、Cloudflare 或 Kubernetes Ingress 後面時，直接寫 `strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]` 會造成嚴重的 IP 偽造漏洞：
- 攻擊者可自行送出 `X-Forwarded-For: 1.2.3.4`，代理伺服器會把真實 IP 接在後面變成 `1.2.3.4, 203.0.113.9`。若取第一個值，攻擊者就能任意偽造來源 IP 繞過登入限流、污染 Session 與稽核日誌。

`transport/http.ClientResolver` 採用標準的**由右至左剝離（Right-to-Left Peeling）**演算法：

```text
收到連線 RemoteAddr = 10.0.1.5（在 TrustedCIDRs 內）
X-Forwarded-For = "1.2.3.4 (攻擊者偽造), 203.0.113.9 (真實用戶), 10.0.2.8 (第二層內網代理)"
                                                                       ▲
  1. 檢查 RemoteAddr (10.0.1.5) → 在 TrustedCIDRs 內，由右往左剝離      │
  2. 檢查最右側 10.0.2.8         → 在 TrustedCIDRs 內，繼續往左         │
  3. 檢查下一個 203.0.113.9      → 不在 TrustedCIDRs 內 → 停止！這就是真實 Client IP
  （若 RemoteAddr 本身就不在 TrustedCIDRs 內，所有 X-Forwarded-* 標頭一律忽略！）
```

### 在下游讀取不可偽造的用戶端資訊

掛上 `transport.ClientMiddleware(resolver)` 後，下游任何 Handler、Session 或稽核服務只要呼叫 `ClientFromContext` 即可取得可信來源：

```go title="在 Handler 讀取不可偽造的用戶端 IP 與來源可信旗標 ✅"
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

## 2. 安全標頭中介層（`SecurityHeaders`）

`transport/http` 內建兩組可直接套用的安全標頭設定：

| 設定函式 | 適用路由 | 預設標頭摘要 |
|---|---|---|
| `transport.DefaultSecurityHeadersConfig()` | 一般網站與公開／業務 API | `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: strict-origin-when-cross-origin`、基本 `Content-Security-Policy`、`Permissions-Policy`（HTTPS 連線自動加掛 `Strict-Transport-Security`） |
| `transport.AdminSecurityHeadersConfig()` | 管理後台、認證（`/auth/*`）、權限（`/roles/*`）、設定（`/settings/*`）API | 繼承預設安全標頭，並強制加上 **`Cache-Control: no-store`** 與 **`Referrer-Policy: no-referrer`**，防止瀏覽器或中介快取暫存敏感回應 |

---

## 3. 嵌入式 SPA 靜態伺服（`SPAHandler`）

如果你想把 React / Vue / Svelte 等單頁應用打包進單一 Go 執行檔（透過 `embed.FS` 或 `kernel/vfs.Overlay`）直接與後端 API 一起部署，使用 `transport.NewSPAHandler`：
- **嚴格區分 API 路由**：找不到檔案時，凡符合 `APIPrefixes`（如 `/api/`、`/livez`）的路徑一律回 **404**，絕不誤回 `index.html`。
- **正確的快取策略**：`ImmutablePrefixes`（如 `/assets/` 帶內容雜湊的 JS/CSS）回傳 `Cache-Control: public, max-age=31536000, immutable`；`index.html` 回傳 `Cache-Control: no-cache` 搭配 `ETag`（支援 `If-None-Match` → `304 Not Modified`）。
- **路徑穿越防護**：自動阻擋 `..` 等非法路徑。

---

## 4. 完整組裝範例

```go title="串接 ClientResolver、SecurityHeaders 與 SPAHandler ✅"
package main

import (
	"io/fs"
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildProductionHTTPHandler(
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

## 5. 常見誤區

- **❌ 誤區：把 `TrustedCIDRs` 設成 `0.0.0.0/0`**
  這等於信任全網際網路任意請求自帶的 `X-Forwarded-For`，完全失去防偽造意義。請只填入你實際的內網代理或 Load Balancer 網段。
- **❌ 誤區：在 `SPAHandler` 忘記把所有後端前綴都放進 `APIPrefixes`**
  若遺漏 `/api/`，前端打錯 API 路徑時會收到 `200 OK` + `index.html`，讓前端解析 JSON 報錯且難以排查。

## 下一步

- 需要為對外 API 規劃版本路徑、棄用 Header 與 OpenAPI 文件？繼續閱讀 **[API 版本控管與 OpenAPI](api-versioning.md)**。
