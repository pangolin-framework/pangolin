---
title: Reverse-Proxy Trust and Security Headers (ClientResolver / SecurityHeaders)
sidebar_label: Proxy & Security Headers
description: Learn how to wire panGOlin's trusted reverse-proxy ClientResolver and standard/admin SecurityHeaders middleware in transport/http.
---

> **Split into focused pages**: Embedded SPA static hosting (`SPAHandler`) now lives in [Embedded SPA Hosting](spa-hosting.md).
>
> **Where You Are in the Architecture**: `Nginx / Cloudflare / Ingress →` **`[ ClientResolver → SecurityHeaders → API Router ]`** `→ Business Endpoints`
>
> **Recommended Prerequisite**: Read [HTTP Request Pipeline and Endpoints](http-and-audit.md) first.

:::tip[New in v0.3.0]
`ClientResolver` and `SecurityHeaders` are added in **v0.3.0** inside `transport/http` with zero external dependencies.
:::

## 1. Trusted Reverse-Proxy Resolution (`ClientResolver`)

### Why Can't You Just Read the First IP in `X-Forwarded-For`?

Behind Nginx, Cloudflare, or Kubernetes Ingress, taking `strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]` introduces an IP spoofing vulnerability:
- An attacker can send `X-Forwarded-For: 1.2.3.4`; the proxy appends the real IP, producing `1.2.3.4, 203.0.113.9`. Reading the first value lets attackers spoof IPs to bypass login rate limits and poison sessions and audit logs.

`transport/http.ClientResolver` implements industry-standard **Right-to-Left Peeling**:

```text
Incoming RemoteAddr = 10.0.1.5 (inside TrustedCIDRs)
X-Forwarded-For = "1.2.3.4 (attacker spoof), 203.0.113.9 (real client), 10.0.2.8 (internal proxy hop)"
                                                                         ▲
  1. Check RemoteAddr (10.0.1.5)  → inside TrustedCIDRs; peel right-to-left
  2. Check rightmost 10.0.2.8     → inside TrustedCIDRs; continue peeling
  3. Check next 203.0.113.9       → NOT in TrustedCIDRs → STOP! Unforgeable real Client IP
  (If RemoteAddr itself is NOT in TrustedCIDRs, ALL X-Forwarded-* headers are ignored!)
```

### Reading the Verified Client IP Downstream

```go title="Read the unforgeable client IP and trust flag inside any handler ✅"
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

## 2. Security Headers Middleware (`SecurityHeaders`)

| Preset | Intended Routes | Default Headers Summary |
|---|---|---|
| `transport.DefaultSecurityHeadersConfig()` | General web pages & business APIs | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, baseline `Content-Security-Policy`, `Permissions-Policy` (plus HSTS on HTTPS) |
| `transport.AdminSecurityHeadersConfig()` | Admin, auth (`/auth/*`), permission (`/roles/*`), and settings (`/settings/*`) APIs | Extends default headers with mandatory **`Cache-Control: no-store`** and **`Referrer-Policy: no-referrer`** so browsers and proxies never cache sensitive responses |

---

## 3. Complete Wiring Example

```go title="Chain ClientResolver and SecurityHeaders ✅"
package main

import (
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildProductionHTTPHandler(
	apiHandler http.Handler,
	adminHandler http.Handler,
) (http.Handler, error) {
	// 1. Configure trusted internal proxy / Load Balancer CIDRs
	resolver, err := transport.NewClientResolver(transport.ProxyConfig{
		TrustedCIDRs: []string{"10.0.0.0/8", "127.0.0.1/32"},
	})
	if err != nil {
		return nil, err
	}

	// 2. Mount routes: wrap admin APIs with AdminSecurityHeadersConfig (Cache-Control: no-store)
	mux := http.NewServeMux()
	mux.Handle("/api/", apiHandler)
	mux.Handle("/admin/", transport.SecurityHeaders(transport.AdminSecurityHeadersConfig())(adminHandler))

	// 3. Wrap outer mux with default SecurityHeaders and ClientResolver
	h := transport.SecurityHeaders(transport.DefaultSecurityHeadersConfig())(mux)
	h = transport.ClientMiddleware(resolver)(h)
	return h, nil
}
```

---

## 4. Common Pitfalls

- **❌ Pitfall: Setting `TrustedCIDRs` to `0.0.0.0/0`**
  That trusts `X-Forwarded-For` from anyone on the internet and defeats anti-spoofing completely. Only list your real internal proxy or Load Balancer CIDRs.

## Next Steps

- Need to bundle a frontend SPA into a single Go binary? Continue to **[Embedded SPA Hosting](spa-hosting.md)**.
- Need versioned API routes, deprecation headers, and per-version OpenAPI specs? Continue to **[API Versioning & OpenAPI](api-versioning.md)**.
