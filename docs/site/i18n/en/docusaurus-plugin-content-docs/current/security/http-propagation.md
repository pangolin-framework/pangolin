---
title: Signed Cross-Service Context Propagation (transport/http/propagation)
sidebar_label: Context Propagation
description: Safely propagate identity, scope, locale, and trace state across services using signed X-Pangolin-Context headers, short TTLs, and caller allowlists.
---

> **Related topic**: Extracted from the multi-service guide. For per-tenant database routing, see [Per-Tenant Databases and Hybrid Routing](../platform/multi-service-and-tenant-db.md).

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` adds `transport/http/propagation` to support smooth evolution from modular monoliths to multi-service architectures. `v0.5.1` enforces fail-closed `propagation.Middleware` defaults that reject missing or duplicate headers.
:::

## Signed Cross-Service Context Propagation (`transport/http/propagation`)

When splitting services, upstream callers construct a `propagation.NewSigner` and wrap their HTTP client with `&propagation.RoundTripper{Base, Signer}` to sign current `identity` (including `Actor` impersonation), `scope`, `i18n`, and `observability` trace state into the `X-Pangolin-Context` header using `security/keyring` (`HS256`/`EdDSA`). Downstream services attach `propagation.Middleware` (fail-closed by default against missing or duplicate headers, stripping the raw header after verification) to enforce signature verification, 60-second TTL + clock skew bounds, and caller allowlists before restoring trusted context.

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

## Outbound HTTP Resilience Client & RFC 8693 Token Exchange

- **`github.com/pangolin-framework/pangolin/platform/httpclient`**: Provides dial-time SSRF protection (blocking DNS rebinding and cloud metadata), redirect refusal by default (stripping `Authorization` / `Cookie` across origins when enabled), idempotent-only retries driven by `clock.TimerClock` and bounded `Retry-After`, per-host circuit breakers, W3C `traceparent` injection, and `RedactURL` / `RedactHeaders`.
- **`github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange`**: Zero-dependency RFC 8693 OAuth 2.0 Token Exchange `http.RoundTripper` enforcing HTTPS, disabling redirects, caching by `SHA-256(subjectToken)` with singleflight coalescing, failing closed without forwarding the original token, and redacting secrets from errors.
