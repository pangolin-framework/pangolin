# `platform/httpclient`

`platform/httpclient` provides a hardened outbound `*http.Client` and `http.RoundTripper` built solely on the Go standard library plus `kernel/clock` and `observability`.

## Key Controls

- **Dial-time SSRF protection** (`ssrf.go`): Validates URL scheme (`https` by default), forbids userinfo, internal hostnames, and blocked IP ranges (loopback, RFC 1918, ULA, link-local/cloud metadata, CGNAT, NAT64, tunneling, multicast, reserved), and re-validates every resolved IP inside `DialContext` to prevent DNS rebinding.
- **Redirect hardening**: Disables redirects by default (`MaxRedirects == 0` returns `ErrRedirectBlocked`). When enabled, re-validates target URLs and strips `Authorization`, `Proxy-Authorization`, and `Cookie` on cross-origin redirects.
- **Idempotent retries**: Retries only idempotent methods (`GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`) or requests carrying `Idempotency-Key` on retryable transport failures or HTTP `429`/`502`/`503`/`504`, using `kernel/clock` and bounded `Retry-After`.
- **Per-host circuit breaker** (`breaker.go`): `Closed` / `Open` / `HalfOpen` state machine driven by `kernel/clock`.
- **Observability & redaction**: Automatically injects W3C `traceparent` when present in context and provides `RedactURL` and `RedactHeaders`.
