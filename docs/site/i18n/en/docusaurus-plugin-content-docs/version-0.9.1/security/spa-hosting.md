---
title: Embedded SPA Hosting (SPAHandler)
sidebar_label: Embedded SPA
description: Serve React, Vue, or Svelte SPAs from a single Go binary with transport/http.NewSPAHandler using embed.FS or kernel/vfs.Overlay.
---

> **Where You Are in the Architecture**: `Nginx / Cloudflare / Ingress → ClientResolver → SecurityHeaders →` **`[ API Router / SPAHandler ]`**
>
> **Recommended Prerequisites**: Read [Reverse-Proxy Trust and Security Headers](http-hardening.md), [HTTP Request Pipeline and Endpoints](http-and-audit.md), and [Module Asset Overlay (`kernel/vfs`)](../fundamentals/vfs.md) first.

:::tip[New in v0.3.0]
`SPAHandler` is added in **v0.3.0** inside `transport/http` with zero external dependencies.
:::

## 1. Embedded SPA Serving (`SPAHandler`)

When bundling a React / Vue / Svelte SPA inside your Go binary via `embed.FS` or `kernel/vfs.Overlay`, use `transport.NewSPAHandler`:
- **Strict API Separation**: Missing paths under `APIPrefixes` (e.g., `/api/`, `/livez`) strictly return **404**, never `index.html`.
- **Smart Cache Headers**: Hashed files under `ImmutablePrefixes` (e.g., `/assets/`) get `Cache-Control: public, max-age=31536000, immutable`; `index.html` gets `Cache-Control: no-cache` + `ETag` (`304 Not Modified`).
- **Path Traversal Guard**: Blocks `..` traversal attempts automatically.

---

## 2. Complete Wiring Example

```go title="Chain SPAHandler, SecurityHeaders, and ClientResolver ✅"
package main

import (
	"io/fs"
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildSPAHTTPHandler(
	apiHandler http.Handler,
	adminHandler http.Handler,
	frontendFS fs.FS, // Accepts embed.FS or *kernel/vfs.Overlay
) (http.Handler, error) {
	// 1. Configure trusted internal proxy / Load Balancer CIDRs
	resolver, err := transport.NewClientResolver(transport.ProxyConfig{
		TrustedCIDRs: []string{"10.0.0.0/8", "127.0.0.1/32"},
	})
	if err != nil {
		return nil, err
	}

	// 2. Create the embedded SPA Handler
	spa, err := transport.NewSPAHandler(transport.SPAConfig{
		FS:                frontendFS,
		IndexFile:         "index.html",
		APIPrefixes:       []string{"/api/", "/admin/", "/livez", "/readyz"},
		ImmutablePrefixes: []string{"/assets/"},
	})
	if err != nil {
		return nil, err
	}

	// 3. Mount routes: wrap admin APIs with AdminSecurityHeadersConfig (Cache-Control: no-store)
	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/admin/", transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(adminHandler))
	mux.Handle("/", spa)

	// 4. Wrap outer mux with default SecurityHeaders and ClientResolver
	h := transport.SecurityHeaders(transport.DefaultSecurityHeadersConfig())(mux)
	h = transport.ClientMiddleware(resolver)(h)
	return h, nil
}
```

---

## 3. Common Pitfalls

- **❌ Pitfall: Omitting backend prefixes from `SPAHandler.APIPrefixes`**
  Without `/api/` in `APIPrefixes`, a mistyped frontend API path returns `200 OK` + `index.html`, causing confusing JSON parse failures.

## Next Steps

- Review trusted proxy resolution and security header presets in **[Reverse-Proxy Trust and Security Headers](http-hardening.md)**.
- Need versioned API routes, deprecation headers, and per-version OpenAPI specs? Continue to **[API Versioning & OpenAPI](api-versioning.md)**.
