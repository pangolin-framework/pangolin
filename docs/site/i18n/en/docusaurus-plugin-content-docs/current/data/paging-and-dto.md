---
title: Unified Paging, Keyset SQL & Typed Query DTOs
sidebar_label: Paging & Query DTOs
description: Build bounded offset and keyset cursor pagination, explicit zero-reflection DTO mapping, typed query decoding, and automatic OpenAPI 3.1 schemas using application/paging, persistence/database, and transport/http.
---

# Unified Paging, Keyset SQL & Typed Query DTOs

:::tip[New in v0.12.0]
This page documents the unified `application/paging` contract, `persistence/database` keyset SQL primitives, `transport/http` `TypedQueryEndpoint`, and automatic OpenAPI 3.1 DTO schemas (ADR29).
:::

panGOlin Framework provides full-stack pagination and DTO ergonomics across three strictly decoupled packages (ADR29), while preserving two deliberate non-goals: **no reflection AutoMapper and no universal `CrudAppService`**.

## 1. Pure Stdlib Paging Contract (`application/paging`)

`github.com/pangolin-framework/pangolin/application/paging` depends solely on the Go standard library (enforced by `PAGING_CONTRACT_PURITY`: no internal framework imports, third-party modules, `database/sql`, `database/sql/driver`, or `net/http`):

- **Mutually exclusive bounded offset and keyset cursor**: `Config.Normalize` turns `PageRequest` into `NormalizedRequest` (`DefaultLimit`, `MaxLimit`, `DefaultMaxOffset = 10000`). Passing both `Offset > 0` and `Cursor` fails closed with `paging.ErrModeConflict`.
- **Scope- and filter-bound cursors**: `paging.NewBinding().Add(...).Digest()` binds tenant, scope, and filter dimensions. `EncodeCursor` / `DecodeCursor` support optional HMAC signing with constant-time comparison; cross-tenant or cross-filter replay returns `paging.ErrCursorMismatch`. Legacy unsigned base64url JSON cursors (such as `modules/apikey` v0.8.2) remain supported via `EncodeRawJSONCursor` / `DecodeRawJSONCursor`.
- **Allowlisted sorting**: `ParseSortExpr` accepts only fields declared in `AllowedSorts` and rejects duplicate sort keys.
- **Generic pages & zero-reflection mapping**: Build `PageResult[T]` (`Items`, `Total`, `Limit`, `Offset`, `NextCursor`, `HasMore`) with `BuildPage` / `SlicePage`, then project to DTOs explicitly using `MapSlice` / `MapSliceErr` / `MapPage` / `MapPageErr`.

## 2. Database Primitives & Dependency Direction (`persistence/database`)

`persistence/database` **must never import `application` or `application/paging`** (enforced by `PERSISTENCE_NO_APPLICATION_IMPORT`); repository/store adapters translate contracts explicitly:

- `DefaultMaxOffset = 10000` and `QuerySpec.MaxOffset` cap deep offsets.
- `WhereBuilder.KeysetAfter(bounds...)` and `EntitySelect.After(bounds...)` render portable lexicographic disjunctions across PostgreSQL, MySQL, and SQLite without row-value syntax differences, converting `time.Time` values automatically via `TimestampParam`.
- `QuerySpec.KeysetAfter` is mutually exclusive with `Offset > 0`, must match the leading `OrderBy` prefix, and is validated against `AllowedSorts`.

## 3. Transport Decoding, Typed Query Endpoints & OpenAPI 3.1 (`transport/http`)

- `ParsePageRequestRaw` / `ParsePageRequest` strictly parse `limit`, `offset`, `cursor`, and `sort`. `WriteError` maps `paging.Err*` sentinels to HTTP `400` problem codes.
- `DecodeQuery[Req]` strictly decodes `query`/`path` struct tags (including embedded `paging.PageRequest`), rejects unknown query parameters by default, bounds slices, and runs `Validate() error` (HTTP `422`).
- `TypedQueryEndpoint[Req, Res]` executes inside a read-only UOW and supports `WithQueryDecodeOptions` and `WithResourcePolicy`. `tools/archguard` enforces `AUTHZ_ENDPOINT_REQUIRES_POLICY` on `TypedQueryEndpoint`.
- `VersionedRouter` automatically compiles OpenAPI 3.1 schemas via `internal/jsonschema.CompileOpenAPIType` for `CommandEndpoint`, `QueryEndpoint`, `TypedQueryEndpoint`, and explicit `RouteMeta.{RequestBody,QueryParams,ResponseBody}` (allowing `map[string]any`, root slices/arrays, and promoted fields from unexported anonymous embedded structs while still failing closed on channels, funcs, non-string map keys, and recursive cycles).

### Minimal Example

See the complete runnable example at `examples/basics/paging-dto/main.go` (`go -C examples/basics run ./paging-dto`):

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type bookCursor struct {
	CreatedAt time.Time `json:"t"`
	ID        string    `json:"i"`
}

func buildNextPageQuery(ctx context.Context, meta *database.EntityMeta[struct{}], after bookCursor) (string, []any, error) {
	return meta.Select("id", "title", "created_at").
		OrderBy("created_at", true).
		OrderBy("id", false).
		After(
			database.KeysetBound{Field: "created_at", Desc: true, Value: after.CreatedAt},
			database.KeysetBound{Field: "id", Desc: false, Value: after.ID},
		).
		Page(21, 0).
		Build(ctx, database.PostgresDialect)
}

func mapBooksPage[D any, R any](page paging.PageResult[D], fn func(D) R) paging.PageResult[R] {
	return paging.MapPage(page, fn)
}
```

## 4. Built-in Modules & `--preset crud` Integration

- `modules/apikey` and `modules/organization` reuse `application/paging` and `WhereBuilder.KeysetAfter` internally while keeping full API compatibility and `apikey`'s v0.8.2 cursor wire format.
- Five built-in modules add optional `Paged*Store` interfaces (keeping existing store interfaces and legacy fallback intact), real SQL pagination, Memory/Cached implementations, and HTTP `?cursor=` support:
  - `modules/identity` (`AccountPageStore`, `ListAccountsPage`)
  - `modules/filemanagement` (`PagedStore`, `ListVisibleChildrenPage`, `ListTrashPage`)
  - `modules/objectversioning` (`PagedStore`, `ListPage` / `ListVersionsPage`)
  - `security/policy` (`PagedGrantStore`, `ListRolesPage`, `ListRoleAssignmentsPage`)
  - `platform/features` (`PagedEditionStore`, `ListEditionsPage`, batch-loading `edition_features` via `IN`)
- `pangolin module add <name> --preset crud --depends persistence,authorization` generates `List<Entity>Query`, `EntityMeta` keyset `ListPage` (`MaxLimit: 101`), `paging.MapPage`, `GET /<name>` (`TypedQueryEndpoint`), and pagination/replay tests.

`DecodeQuery` and `ParsePageRequestRaw` reject the whole query with HTTP 400 for a bad percent escape or an unescaped semicolon, even when unknown parameters are allowed. OpenAPI 3.1 describes `[]byte` as a string with `contentEncoding: base64` and `[N]byte` as a fixed-length array. Recursive pointers, slices and maps fail schema compilation. Versioned routes validate schemas before publishing handlers, so a corrected route can reuse the path.
Built-in lists reject malformed queries and repeated scalar paging keys. File child cursors allow up to 4096 bytes. Return `NextCursor` unchanged. `SlicePage` limits the slice by the remaining item count even for very large limits. OpenAPI represents nil byte slices as `null`, empty slices as empty strings and numeric or boolean fields tagged `json:",string"` as strings.

## Next Steps

- Combine with filters and complex query builders: **[Data Filtering & Queries](data-filtering-and-queries.md)**.
- Scaffold a full paged CRUD vertical slice with the CLI: **[Adding Modules: `pangolin module add`](../reference/cli-module.md)**.
