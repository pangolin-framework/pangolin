---
title: API Versioning, HTTP Hardening & Single-Tenant Preset
description: Configure trusted proxy ClientResolver, security headers, embedded SPA serving, Single-Tenant / Host-Only preset, and multi-version OpenAPI routing.
---

:::tip[New in v0.3.0]
This page covers **v0.3.0** additions to `transport/http` hardening (`ClientResolver`, `SecurityHeaders`, `SPAHandler`), the `tenancy.SingleTenant` preset, and `VersionedRouter` + versioned OpenAPI generation.
:::

## 1. Trusted Proxy (`ClientResolver`), Security Headers & Embedded SPA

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

- **`ClientResolver`**: Peels `X-Forwarded-For` right-to-left (with `X-Real-IP` fallback) strictly for connections from `TrustedCIDRs`, storing tamper-proof `ClientInfo` (`IP` + `Trusted`) in a package-private `ambient.Var`.
- **`SecurityHeaders`**: Ships `DefaultSecurityHeadersConfig()` (strict CSP, `nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy`, HTTPS HSTS) and `AdminSecurityHeadersConfig()` (adding `Cache-Control: no-store` and `Pragma: no-cache`).
- **`SPAHandler`**: Serves embedded SPAs over any `io/fs.FS` (including `*kernel/vfs.Overlay`) with History API fallback, `index.html` `no-cache` + ETag (`304`), immutable caching for hashed assets, traversal protection, and strict `404` on `APIPrefixes`.

---

## 2. Single-Tenant / Host-Only Preset

For single-organization or self-hosted deployments, `tenancy.NewSingleTenant` and `transport/http.WithSingleTenant` automatically bind the fixed `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}`:

- Removes per-route tenant hint boilerplate while keeping **the exact same multi-tenant database schema** for a smooth future upgrade path.
- Foreign tenant credentials or headers continue to fail closed.

---

## 3. API Versioning & OpenAPI Grouping

`transport/http.VersionedRouter` hosts multiple API versions side by side (e.g. `/api/v1` and `/api/v2`) while keeping built-in unversioned endpoints (`/livez`, `/readyz`) untouched:

- **Deprecation & Sunset Headers**: Supports group- and route-level RFC 9745 `Deprecation`, RFC 8594 `Sunset`, and `Link` (`rel="successor-version"`) headers.
- **Versioned OpenAPI CLI Generation**:

```bash
pangolin generate openapi \
  --versions v1,v2 \
  --deprecated v1 \
  --sunset v1=2027-06-30T00:00:00Z \
  --out-dir api/openapi
```
