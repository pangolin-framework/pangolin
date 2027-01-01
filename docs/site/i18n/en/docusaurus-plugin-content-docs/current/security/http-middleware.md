---
title: HTTP Middleware & DI Binding
sidebar_label: Middleware & DI
description: Compose native HTTP middleware chains explicitly with transport/http Application, BuildAround, BindService, and BindHandler, including official ordering rules and five-module security header guidance.
---

:::tip[New in v0.9.0]
In **v0.9.0**, `transport/http` adds an opt-in native `func(http.Handler) http.Handler` assembler and DI binding helpers. All existing modules require zero migration, and **no middleware, security headers, or path exemption lists are mounted by default**.
:::

## 1. Host-Owned Ordering and Two Assembly Paths

The host exclusively owns every `Use` call, layer, and order. Requests enter in this order:

`Global Use (registration order) → Outer Group → Inner Group → Route Local → Handler`

Responses unwind in reverse order. If any middleware short-circuits, inner middleware and the terminal handler do not run and control returns outward.

| Path | Methods | Scope & Boundaries |
|---|---|---|
| Wrap existing entry | `BuildAround(existing)` | Wraps an existing `ServeMux`, `VersionedRouter`, or protocol server; permits global `Use` only, rejects groups/routes, and preserves existing `404`/`405`/redirect behavior |
| Build new routes | `Group()` / `Handle()` / `Build()` | Compiles new routes onto `http.NewServeMux()`; `Group()` inherits middleware only and **does not concatenate URL prefixes**; global middleware runs before route matching (observing `404`/`405`) |

Both `Build()` and `BuildAround()` seal the `Application` once and never return a partially constructed handler on failure.

## 2. Complete Example: Plain Assembly (`BuildAround` and `Group` / `Build`)

This example demonstrates both wrapping an existing handler with `BuildAround` and building new routes with group-scoped headers via `Build`:

```go
package example

import (
	"net/http"

	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func WrapExisting(existing http.Handler, proxy *pghttp.ClientResolver) (http.Handler, error) {
	a := pghttp.NewApplication()
	if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return nil, err
	}
	return a.BuildAround(existing)
}

func BuildRoutes(command http.Handler, proxy *pghttp.ClientResolver, metrics pghttp.Middleware) (http.Handler, error) {
	a := pghttp.NewApplication()
	if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return nil, err
	}
	api := a.Group()
	if err := api.Use(pghttp.SecurityHeaders(pghttp.DefaultSecurityHeadersConfig())); err != nil {
		return nil, err
	}
	if err := api.Handle("POST /books", command, metrics); err != nil {
		return nil, err
	}
	return a.Build()
}
```

## 3. Complete Example: DI Binding (`BindService` / `BindHandler`)

`transport/http` intentionally does not expose a bare `UseService[T]` helper. Modules register `Operation`-scoped bindings in `Configure` via `BindService[Owner, T]` and `BindHandler[Owner, T]` (missing dependencies fail at `Seal`), then attach them explicitly in `Start` with `NewApplicationWithRuntime(rt)` and `ServerParticipant.Wrap`:

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type AuditMiddleware struct{}

func (m *AuditMiddleware) Wrap(next http.Handler) http.Handler {
	return next
}

type BooksHandler struct{}

func (h *BooksHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

type ServerModule struct {
	useAudit    func(*pghttp.Application) error
	handleBooks func(*pghttp.Application, string, ...pghttp.Middleware) error
	Handler     http.Handler
}

func (m *ServerModule) Configure(b module.RootBuilder) error {
	if err := module.AddOperation(b.Services(), func() *AuditMiddleware {
		return &AuditMiddleware{}
	}); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func() *BooksHandler {
		return &BooksHandler{}
	}); err != nil {
		return err
	}
	var err error
	m.useAudit, err = pghttp.BindService[ServerModule, *AuditMiddleware](b)
	if err != nil {
		return err
	}
	m.handleBooks, err = pghttp.BindHandler[ServerModule, *BooksHandler](b)
	return err
}

func (m *ServerModule) Start(ctx context.Context, rt module.Runtime) error {
	p := pghttp.NewServerParticipant(nil)
	if err := runtime.RegisterParticipant(rt, p); err != nil {
		return err
	}
	a, err := pghttp.NewApplicationWithRuntime(rt)
	if err != nil {
		return err
	}
	if err := m.useAudit(a); err != nil {
		return err
	}
	if err := m.handleBooks(a, "GET /books"); err != nil {
		return err
	}
	h, err := a.Build()
	if err != nil {
		return err
	}
	m.Handler = p.Wrap(h)
	return nil
}
```

- `NewApplicationWithRuntime(rt)` captures only `rt.OpenScope`, never retaining the `Runtime` or any registrar handle.
- When any DI binding is attached, each request opens exactly one `Operation` scope after admission (passed via a private `ambient.Var[di.Scope]`) and always closes it with `context.WithoutCancel(r.Context())` on success, short-circuit, cancellation, or panic.
- Reusing a bound closure across hosts fails the private token check and returns a safe `500` problem response.

## 4. Security Invariants and Official Middleware Ordering

When combined with [HTTP Request Pipeline & Endpoints](http-and-audit.md) and [Reverse-Proxy Trust & Security Headers](http-hardening.md), protected `Pipeline`/`Endpoints` keep the fixed `Authenticate → ResolveTenant → ResolveScope` sequence, commit before writing `2xx`, and report `UOW_COMMIT_UNKNOWN` for uncertain commit outcomes. Keep `ServerParticipant.Wrap` outermost for admission and drain.

| Middleware | Prerequisite Data | Recommended Layer | Consequence of Misordering / Misuse |
|---|---|---|---|
| `ClientMiddleware` | Trusted proxy CIDRs (`NewClientResolver`) | Outermost global or targeted entry | Downstream cannot read trusted `ClientInfo` (real IP / forwarded HTTPS) |
| `ratelimit.Middleware` | `ClientInfo` for `DimensionIP`; `scope.Binding` for tenant dimensions | IP rules after `ClientMiddleware`; tenant rules after trusted binding | Rules missing their dimension are skipped while remaining rules still run |
| `features.RequireFeatureMiddleware` | Valid `scope.Binding` | Inside authenticated chain (after `propagation.Middleware`) | Rejects (`403`) before scope exists; use `RequireFeature` inside `WithEntry` for public endpoints |
| `propagation.Middleware` | Valid signing key and `ScopeResolver` | Dedicated internal service paths only | Short-circuits (`401`/`403`) when missing/unauthorized; do not apply to anonymous/public routes |
| `i18n.Middleware` | None for locale negotiation; `scope.Binding` for tenant timezone | Outer layer may negotiate locale | Outer layer cannot observe tenant timezone attached later |
| `SecurityHeaders` | `ClientInfo` for forwarded HTTPS HSTS | Target API group or single route | Inner `Header.Set` overrides outer headers; global application can break interactive/protocol endpoints |

## 5. Five-Module Security Header Guidance and Rollback

- **`objecttags`, `objectversioning`, `serialnumber`**: No security headers by default; if explicitly enabled by the host, apply them only to targeted API groups or individual endpoints.
- **`oidcserver`**: Keep outside generic security-header chains so default CSP/`Referrer-Policy`/`X-Frame-Options` do not override protocol endpoints or interactive login pages.
- **`realtime` (SignalR)**: Keep `OPTIONS`, negotiate, and WebSocket upgrade routes outside generic security-header chains.
- **HSTS and rollback**: If an edge proxy owns HSTS, explicitly clear `SecurityHeadersConfig.HSTS`. To roll back, remove the opt-in wrapper; HSTS cached by browsers persists until its max-age expires.

## 6. Static Ordering Checks

During development, run `pangolin middleware-check -dir .` or call `tools/archguard.CheckMiddlewareOrder` to flag statically proven ordering conflicts (warnings exit `0` and never rewrite code). See [Architecture Guardrails (archguard) & AI Anti-Patterns](../reference/archguard-and-anti-patterns.md).

For typed startup options, see [Typed Startup Options](../fundamentals/options.md).


---

## 7. CORS, Session CSRF & Controlled Streaming Endpoints (`transport/http`)

- **Fail-Closed CORS (`NewCORSMiddleware`)**: Rejects empty configs and `*` combined with `AllowCredentials: true`; validates strict `http(s)://host[:port]` origins; always emits `Vary: Origin`; emits zero `Access-Control-Allow-*` headers for disallowed origins; returns `204` on preflight with `MaxAge <= 24h`.
- **Session CSRF (`NewCSRFProtector` / `SessionCSRFCredentials`)**: Checks `Sec-Fetch-Site` and `Origin`/`Referer` plus `security/keyring`-backed HMAC tokens (`X-CSRF-Token` header or bounded `_csrf` form field restoring `r.Body`).
- **Streaming Endpoints**: `SSEEndpoint` runs full `admit` and zero-UOW verification before `200 OK`, using `ResponseController.SetWriteDeadline`, `clock.EffectiveTimer` heartbeats, and `runtime.BeforeCancel` shutdown events. `StreamUploadEndpoint` streams via `MaxBytesReader` + `MultipartReader`; `StreamDownloadEndpoint` emits RFC 6266 `Content-Disposition` and `nosniff`.
