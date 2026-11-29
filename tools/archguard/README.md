# `tools/archguard`

Zero-dependency, `go/ast`-based architectural and SQL-safety guardrails for panGOlin projects.

- **Layer boundaries**: enforces pure `domain` (no DB/HTTP/runtime imports), clean `application` (no concrete DB drivers or HTTP adapters), and no `examples/` imports from production packages.
- **UOW bypass prevention**: flags direct `sql.Open`, `pgxpool.New`, `.BeginTx()`, and `.Pool()` outside declared infrastructure directories.
- **SoftDelete escape scan**: flags raw SQL `SELECT`/`UPDATE` literals targeting declared `SoftDeleteTables` that omit `deleted_at` unless explicitly annotated with `//archguard:allow-soft-delete-escape reason=...`.
