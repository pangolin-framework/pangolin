# application/paging

Unified, zero-dependency Application Query Contract for panGOlin.

## Boundary

- **Go standard library only**: imports no framework internal packages, no third-party dependencies, no `database/sql`, no `database/sql/driver`, and no `net/http`. Enforced statically by `tools/archguard` (`PAGING_CONTRACT_PURITY`) and `scripts/contracts.py`.
- `persistence/database` does not import this package; repository/store adapters translate between `paging` contracts and `persistence/database` SQL primitives (`WhereBuilder.KeysetAfter`, `QuerySpec`, `EntityMeta`).
- `transport/http` parses query/path DTOs and HTTP pagination parameters into `PageRequest` / `NormalizedRequest`.

## Public API

- **Contracts & Normalization**: `PageRequest`, `PageResult[T]`, `SortField`, `SortDirection`, `Config`, `NormalizedRequest` (`FetchLimit()`, `UsingCursor()`), `Config.Normalize(req)`.
- **Sorting**: `ParseSortExpr(raw)` supports `-created_at,id`, `created_at:desc,id:asc`, and `+name`, rejecting duplicates, mixed syntax, control chars, and invalid directions.
- **Cursor Codecs**:
  - `BindingDigest(parts...)` / `NewBinding().Add(k, v).Digest()` — deterministic SHA-256 length-prefixed binding digests (order-independent for `Binding`).
  - `EncodeCursor[P]` / `DecodeCursor[P]` — versioned envelope (`{"v":1,"b":"...","p":...}`), constant-time binding check (`ErrCursorMismatch`), optional detached HMAC-SHA256 verification before JSON decode, strict `DisallowUnknownFields`, and length bounds.
  - `EncodeRawJSONCursor[P]` / `DecodeRawJSONCursor[P]` — strict raw JSON Base64RawURL helpers preserving legacy wire formats (e.g. `modules/apikey` v0.8.2 cursors).
- **Page Builders & Zero-Reflection Mapping**: `BuildPage[T]`, `SlicePage[T]`, `MapSlice[In, Out]`, `MapSliceErr[In, Out]`, `MapPage[In, Out]`, `MapPageErr[In, Out]`.

## Errors

All specific sentinels wrap `ErrInvalid` so callers can match either broadly (`errors.Is(err, paging.ErrInvalid)`) or specifically:
`ErrLimitOutOfRange`, `ErrOffsetOutOfRange`, `ErrModeConflict`, `ErrCursorInvalid`, `ErrCursorMismatch`, `ErrDisallowedSort`.

## Verification

```sh
go test -count=1 -race ./application/paging
go test -fuzz=FuzzPagingCursorAndSortExpr -fuzztime=2s ./application/paging
go test -run=^$ -bench=. -benchtime=1x ./application/paging
```

`SlicePage` bounds the fetch by the number of remaining items before adding the offset, including when `MaxLimit` is `math.MaxInt`. See `TestSlicePageMaxLimitWithOffset`.
