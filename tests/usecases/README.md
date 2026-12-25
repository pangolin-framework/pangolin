# panGOlin Use-Case & Journey Test Suite

Black-box verification suite. The current executable inventory is [manifest.json](manifest.json); [USE_CASES.md](USE_CASES.md) preserves the original planning baseline.

## Layout

- `tests/usecases/<area>/`: black-box `<pkg>_test` suites using public APIs and `tests/usecases/internal/ucharness`.
- Optional sub-modules (each with its own `go.mod`):
  - `persistence/bob/bob_uc_test.go`
  - `modules/identity/oidc/oidc_uc_test.go` & `modules/identity/oidc/oidc_p1_uc_test.go`
  - `platform/blob/s3/s3_uc_test.go`
  - `platform/cache/redis/redis_uc_test.go`
  - `platform/tabular/excel/excel_uc_test.go`
- `tests/usecases/variants_guard_test.go`: AST guard checking `>= 3` named variants; this structural check does not prove execution or meaningful assertions. The JSON evidence gate requires the reviewed paths to actually run and pass.
- `tests/usecases/manifest.json`: machine-readable catalog mapping every UC ID to its test function, subtests, engines, and catalogue status. Only same-candidate runtime evidence can establish PASS.
- `tests/usecases/defects.md`: confirmed framework defects (kept RED in tests, never skipped).
- `tests/usecases/deviations.md`: documented differences between `USE_CASES.md` phrasing and the authoritative spec/implementation.

## Running Modes

### 1. SQLite Fast Mode (Default, No External Services)

Runs all SQLite and pure-Go tests (PostgreSQL/MySQL/external-service-only tests skip cleanly with `UC-ENV:`):

```powershell
go test -count=1 ./tests/usecases/...
```

Run the 4 optional sub-modules separately:

```powershell
go -C persistence/bob test -count=1 -run TestUC_ .
go -C modules/identity/oidc test -count=1 -run TestUC_ .
go -C platform/blob/s3 test -count=1 -run TestUC_ .
go -C platform/cache/redis test -count=1 -run TestUC_ .
go -C platform/tabular/excel test -count=1 -run TestUC_ .
```

### 2. Three-Database Mode (SQLite + PostgreSQL + MySQL)

Set the target DSNs before running `go test`:

```powershell
$env:PANGOLIN_TEST_POSTGRES_DSN = "postgres://migration_admin:secret@127.0.0.1:5432/pangolin?sslmode=disable"
$env:PANGOLIN_TEST_MYSQL_DSN    = "disposable_database_admin:secret@tcp(127.0.0.1:3306)/pangolin?parseTime=true&multiStatements=true"
# Optional: fail instead of UC-ENV skipping if PG or MySQL DSN is missing:
$env:PANGOLIN_UC_REQUIRE_ALL_ENGINES = "1"

go test -count=1 ./tests/usecases/...
```

### 3. External Services Mode (NATS JetStream, S3/MinIO, Redis)

Set the corresponding service environment variables to execute `[X]` integration tests instead of `UC-ENV:` skipping:

- **NATS JetStream** (`UC-NATS-01..03`, `UC-RTM-06`):
  - `PANGOLIN_NATS_URL` (e.g. `nats://127.0.0.1:4222`)
  - `PANGOLIN_REALTIME_NATS_URL` (e.g. `nats://127.0.0.1:4222`)
- **S3 / MinIO** (`UC-BLB-08` in `platform/blob/s3`):
  - `PANGOLIN_S3_ENDPOINT`, `PANGOLIN_S3_BUCKET`, `PANGOLIN_S3_REGION`, `PANGOLIN_S3_ACCESS_KEY`, `PANGOLIN_S3_SECRET_KEY`
- **Redis** (`UC-CCH-06` in `platform/cache/redis`):
  - `PANGOLIN_REDIS_ADDR` (e.g. `127.0.0.1:6379`)

Release mode requires every declared engine and all live services; missing configuration is BLOCKED. `scripts/test_runner.py` validates all root and optional-module leaf paths, unique run/pass events, package completion, candidate SHA and raw SHA256. Static `catalogued` status is never execution evidence. Historical and mutation gates run in isolated directories and retain their raw logs. [Invariant traceability](../quality/invariants.json) and [governance status](../quality/governance.json) are checked by `scripts/regression_governance.py`.
