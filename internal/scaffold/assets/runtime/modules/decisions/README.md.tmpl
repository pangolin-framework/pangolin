# modules/decisions

Engine-neutral enterprise decision evaluation layer with strict three-state semantics (`Determined` / `Undetermined`), static JSON Schema binding (`internal/jsonschema`), multi-tenant version resolution, ambient call-stack cycle protection (`kernel/ambient`), recursive sensitive-field and binary-digest redaction, and deadlock-free post-transaction decision logging.

## Key APIs

- `Define[In, Out](name, opts...)` / `RegisterSpec` / `Evaluate[In, Out]` / `EvaluateBatch[In, Out]` / `Service.EvaluateDynamic`
- `UndeterminedCode`: `provider_unavailable`, `model_not_found`, `invalid_input`, `type_mismatch`, `parse_error`, `timeout`, `low_confidence`, `provider_fatal`, `general`
- Multi-tenant version chain: `ModelResolver` -> tenant published -> `__host__` published -> code `FallbackFunc`
- `RedactValue` / `RedactJSON` (masks sensitive fields as `"***"` and `[]byte` / `BinaryAttachment` as `{sha256, length}`)
- `LogStore` / `MemoryLogStore` / `AsyncLogWriter` — inside an active write UOW, logs defer via `uow.OnRootDisposed` + `uow.Detach` so SQLite never self-deadlocks and rolled-back decisions remain auditable.

## Boundaries

- Zero CGO and zero third-party dependencies.
- Never imports `modules/ai`, `modules/aiworkspace`, `modules/workflow`, or `transport/http`.
- Decision logging failures never mutate a determined evaluation result.

## Tests

```sh
go test -race -count=1 ./modules/decisions/...
```

For declarations built with `Define`, log redaction uses the declared Go types for inputs and outputs, including batches and dynamic evaluation. Sensitive tags are masked and byte slices become digests. A failed typed decode logs a digest of the payload.

Redaction applies field tags before flattening anonymous fields. Sensitive embedded values are masked as a unit. Binary fields only contribute a digest and length. Run `go test ./modules/decisions`.
