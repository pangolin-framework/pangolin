# tools/archguard

Zero-dependency Go stdlib static architectural and SQL-safety guardrail for panGOlin repositories.

## Rules

- `LAYER_NO_EXAMPLES_IMPORT`: forbids framework production packages from importing `examples/`.
- `LAYER_DOMAIN_PURITY`: forbids `domain` packages from importing runtime, HTTP, or database/driver packages.
- `LAYER_APPLICATION_BOUNDARY`: forbids `application` packages from importing concrete DB drivers or transport adapters.
- `PAGING_CONTRACT_PURITY`: restricts `application/paging` to Go stdlib only (no framework internal packages, third-party dependencies, `database/sql`, `database/sql/driver`, or `net/http`).
- `PERSISTENCE_NO_APPLICATION_IMPORT`: forbids `persistence/*` from importing `application` or `application/paging`.
- `AUTHZ_ENDPOINT_REQUIRES_POLICY`: enforces explicit `WithPermission`, `WithPublicEntry`, or `WithEntry` policy options on `transport/http` endpoint constructors including `CommandEndpoint`, `QueryEndpoint`, `TypedQueryEndpoint`, HTML, SSE, and stream endpoints.
- `UOW_NO_RAW_DB_OPEN`: flags direct calls and function-value references to `database/sql.Open` / `OpenDB`, `pgx.Connect` / `ConnectConfig`, and `pgxpool.New` / `NewWithConfig` across aliased imports unless annotated with `//archguard:allow-raw-sql reason=<justification>`.
- `UOW_NO_BYPASS`: flags `.Begin()` / `.BeginTx()` / `.Pool()` calls on resolved database handle types (`*sql.DB`, `*sql.Conn`, `*pgxpool.Pool`, `*pgxpool.Conn`, `persistence/database.SQLResource`, including handles acquired via `.Conn()` / `.Acquire()`) while avoiding false positives on unrelated domain types.
- `DATAFILTER_SOFT_DELETE_ESCAPE`: strips SQL comments and flags raw SQL `SELECT`/`UPDATE` literals targeting declared `SoftDeleteTables` (including schema-qualified tables) when no `WHERE`/`ON` predicate references `SoftDeleteColumn` (e.g. `deleted_at IS NULL`), unless annotated with `//archguard:allow-soft-delete-escape reason=<justification>`.
- `SEED_NO_DIALECT_SQL`: flags dialect-specific SQL literals (`ON CONFLICT`, `INSERT IGNORE`, `INSERT OR IGNORE`, `$1`) in seed files unless annotated with `//archguard:allow-dialect-sql reason=<justification>`.

## Capability Boundaries

- All `//archguard:allow-*` directives require a non-empty `reason=...` explanation.
- ArchGuard is a **defense-in-depth static guardrail**, not a security isolation boundary. Tenant/Scope isolation is enforced at runtime by `database.CurrentOwner`, `persistence/uow`, and PostgreSQL `FORCE RLS`.
- Dynamically constructed SQL across function boundaries cannot be fully proven statically; business code should prefer `database.EntityMeta[T]` / `QuerySpec` or `persistence/bob` `ContextualMods` and back any raw SQL with real database integration tests.
- Nested Go sub-modules (directories with their own `go.mod`, such as `persistence/bob` and `examples/moduleapp`) are skipped by root scans and should run their own package/archguard tests.

## v0.9.0 新增

對直接嵌入 domain.ValueObject 的套件，以 go/types 檢查 Validate、NestedValues、私有欄位及自訂相等性誤用。介面抹除型別後仍需執行期檢查。

## 官方 Middleware 靜態順序警告（`CheckMiddlewareOrder`）

獨立診斷入口 `CheckMiddlewareOrder(MiddlewareOrderConfig)`（CLI：`pangolin middleware-check -dir <path>`）與 `archguard.Check` 的阻斷式 `Violation` 分流，只在開發期執行、不附自動修正，單獨出現順序警告時程序結束碼為 0：

- `MW_ORDER_RATELIMIT_BEFORE_CLIENT`：可靜態追溯至具固定 `DimensionIP` 規則的 `ratelimit.NewEngine` 且 `ratelimit.Middleware` 早於 `transport/http.ClientMiddleware`（且前方無有效 `ClientMiddleware`）。
- `MW_ORDER_FEATURE_BEFORE_PROPAGATION`：可證明非 nil evaluator 的 `features.RequireFeatureMiddleware` 在封閉鏈中早於必填標頭模式的 `propagation.Middleware`（且前方無有效提供者）。

所有無法靜態確定的動態規則、條件分支、逸出 `Application`、兄弟群組、可選標頭模式或未知外層包裝一律略過；解析或型別檢查失敗的套件另列 `Unanalyzed`。
