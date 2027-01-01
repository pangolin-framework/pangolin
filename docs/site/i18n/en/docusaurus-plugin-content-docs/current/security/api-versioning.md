---
title: API Versioning & OpenAPI (VersionedRouter)
sidebar_label: API Versioning & OpenAPI
description: Learn how to register versioned API groups with transport/http.VersionedRouter, run coexisting versions with RFC 9745 Deprecation and RFC 8594 Sunset headers, and serve or export per-version OpenAPI 3.1 specs directly from live routes.
---

> **Where You Are in the Architecture**: `HTTP Entry →` **`[ transport/http.VersionedRouter (Version Prefix + Deprecation Headers + OpenAPI Export) ]`** `→ Versioned Handlers / Unversioned Health Checks`
>
> **Recommended Prerequisites**: Read [HTTP Request Pipeline & Endpoints](http-and-audit.md) and [Reverse-Proxy Trust & Security Headers](http-hardening.md) first.

:::tip[New in v0.3.0]
`transport/http.VersionedRouter` is added in **v0.3.0**, using your **actually registered application routes** as the single source of truth for per-version OpenAPI 3.1 output.
:::

## Why Use `VersionedRouter`?

Once mobile apps or external integrations rely on your API, breaking `/api/books` in place disrupts live clients. `VersionedRouter` provides three standard guarantees:
1. **Clean Version Isolation**: Each group mounts under `/api/<name>` (or a custom `Prefix`) and stamps `API-Version` on every response.
2. **Unversioned Platform Endpoints**: Health and metrics endpoints registered via `HandleUnversioned` (`/livez`, `/readyz`, `/metrics`) stay at their root paths with no version prefix or deprecation headers.
3. **Code as Single Source of Truth for OpenAPI**: `OpenAPIDocuments`, `OpenAPIHandler`, and `WriteOpenAPIFiles` generate OpenAPI 3.1 JSON directly from the routes and `RouteMeta` registered on the router—never drifting from live code.

---

## 1. Register Versioned Routes (`Group` & `HandleUnversioned`)

When starting a service, declare your first version group (such as `v1`) alongside unversioned health checks:

```go title="Create a VersionedRouter with v1 routes and unversioned health checks ✅"
package main

import (
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildV1Router(listBooksV1, getBookV1, livez, readyz http.Handler) (*transport.VersionedRouter, error) {
	vr := transport.NewVersionedRouter()

	// 1. Register unversioned platform health endpoints (never prefixed with /api/v1)
	vr.HandleUnversioned("GET /livez", livez)
	vr.HandleUnversioned("GET /readyz", readyz)

	// 2. Declare the v1 group (empty Prefix defaults to "/api/v1")
	v1, err := vr.Group(transport.APIVersion{Name: "v1"})
	if err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books", listBooksV1, transport.RouteMeta{
		Summary:     "List books",
		OperationID: "listBooksV1",
		Tags:        []string{"books"},
	}); err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books/{id}", getBookV1, transport.RouteMeta{
		Summary:     "Get book by ID",
		OperationID: "getBookV1",
		Tags:        []string{"books"},
	}); err != nil {
		return nil, err
	}

	return vr, nil
}
```

---

## 2. Add a New Version and Deprecate the Previous One (`Deprecation` / `Sunset` / `Link`)

When a breaking schema change later requires `v2`, add the `v2` group alongside `v1` and mark `v1` (or individual routes via `RouteMeta`) with standard deprecation headers:

```go title="Serve deprecated v1 alongside active v2 with standard RFC headers ✅"
package main

import (
	"net/http"
	"time"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildCoexistingV1AndV2(listV1, listV2 http.Handler) (*transport.VersionedRouter, error) {
	vr := transport.NewVersionedRouter()

	// Existing v1: marked deprecated with a planned retirement date.
	// Responses to /api/v1/books automatically include:
	//   API-Version: v1
	//   Deprecation: @1782864000
	//   Sunset: Wed, 30 Jun 2027 00:00:00 GMT
	//   Link: <https://docs.example.com/migrations/v1-to-v2>; rel="deprecation"
	deprecatedAt := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	sunsetAt := time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	v1, err := vr.Group(transport.APIVersion{
		Name:            "v1",
		Deprecated:      true,
		DeprecatedAt:    &deprecatedAt,
		SunsetAt:        &sunsetAt,
		DeprecationLink: "https://docs.example.com/migrations/v1-to-v2",
	})
	if err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books", listV1, transport.RouteMeta{Summary: "List books (v1)"}); err != nil {
		return nil, err
	}

	// New v2: serves the updated contract
	v2, err := vr.Group(transport.APIVersion{Name: "v2"})
	if err != nil {
		return nil, err
	}
	if err := v2.Handle(http.MethodGet, "/books", listV2, transport.RouteMeta{Summary: "List books (v2)"}); err != nil {
		return nil, err
	}

	return vr, nil
}
```

> **Per-Route Override**: To deprecate just one endpoint without deprecating the entire `v1` group, set `Deprecated`, `SunsetAt`, and `DeprecationLink` on that route's `RouteMeta`.

---

## 3. Serve or Export Per-Version OpenAPI 3.1 Specs from Live Routes

### Option A: Serve at Runtime (`OpenAPIHandler`)

```go title="Mount per-version OpenAPI 3.1 HTTP endpoints ✅"
func mountOpenAPIEndpoint(vr *transport.VersionedRouter) {
	// Serves one document per registered version:
	//   GET /openapi/v1.json (v1 routes + deprecation flags)
	//   GET /openapi/v2.json (v2 routes)
	// Unknown versions return 404; /livez and /readyz are excluded automatically.
	vr.HandleUnversioned("GET /openapi/", vr.OpenAPIHandler(transport.OpenAPIInfo{
		Title:       "Bookstore API",
		Description: "Bookstore service HTTP API",
	}))
}
```

### Option B: Export Static JSON Files in Build / CI (`WriteOpenAPIFiles`)

When feeding Swagger UI, SDK generators, or API diff checks in CI, call `vr.WriteOpenAPIFiles` from your own project tool (e.g., `cmd/openapi` or `--export-openapi`):

```go title="Export per-version OpenAPI JSON files directly from VersionedRouter ✅"
func exportOpenAPIFiles(vr *transport.VersionedRouter, outDir string) ([]string, error) {
	// Writes <outDir>/v1.json (and <outDir>/v2.json once v2 exists) directly from live routes
	return vr.WriteOpenAPIFiles(outDir, transport.OpenAPIInfo{
		Title:       "Bookstore API",
		Description: "Bookstore service HTTP API",
	})
}
```

---

## 4. Common Pitfalls

- **❌ Pitfall: Registering `/livez` or `/readyz` under `v1.Handle`**
  Health and metrics endpoints belong to platform operations and should never carry version prefixes or `Deprecation` headers—always use `vr.HandleUnversioned`.
- **❌ Pitfall: Maintaining hand-edited OpenAPI copies separate from your router**
  Separate static files drift quickly; generate per-version specs directly from `VersionedRouter` via `OpenAPIHandler` or `WriteOpenAPIFiles`. Since `v0.8.0`, `VersionedRouter` also rejects normalized OpenAPI path collisions at registration time and supports `RouteMeta.SuccessStatus`, `Responses`, `OpenAPIPath`, and `ExcludeFromOpenAPI`.

## Next Steps

- Ready to pin dependency versions or plan a safe cross-version upgrade? Continue to **[Version Selection & Safe Upgrade Guide](../reference/upgrading.md)**.


---

## 5. Multi-Location API Versioning (`Path` / `Query` / `Header`)

`v0.10.0` adds `NewVersionedRouterWithConfig(VersionRouterConfig)` while keeping `NewVersionedRouter()` path-only and backward compatible:

- Supports `VersionLocationPath`, `VersionLocationQuery` (default `api-version`), and `VersionLocationHeader` (default `X-API-Version`) singly or combined, dual-mounting the exact same protected handler on the unversioned base prefix (with first-segment collision checks at registration).
- Conflicting selectors fail closed with `400 AMBIGUOUS_API_VERSION`; unknown versions return `400 UNSUPPORTED_API_VERSION` with `API-Supported-Versions` (pure path-only keeps `404`).
- `UnspecifiedPolicy` supports `UnspecifiedReject` (default), `UnspecifiedAssumeVersion`, and `UnspecifiedAssumeLatestActive`.
- Enabling `Header` emits `Vary: <HeaderName>`; `OpenAPIDocuments` deduplicates routes by `PrimaryLocation`.

---

## 6. Automatic DTO OpenAPI 3.1 Schemas

When registering `CommandEndpoint`, `QueryEndpoint`, or `TypedQueryEndpoint` on `VersionedRouter` (or specifying `RouteMeta.{RequestBody,QueryParams,ResponseBody}` explicitly), panGOlin automatically compiles request body, query/path parameter, and response schemas via `internal/jsonschema.CompileOpenAPIType` (supporting `map[string]any`, root slices/arrays, and promoted fields from unexported anonymous embedded structs while still failing closed on channels, funcs, non-string map keys, and recursive cycles). See [Unified Paging, Keyset SQL & Typed Query DTOs](../data/paging-and-dto.md).
