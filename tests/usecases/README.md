# panGOlin Framework Use-Case Test Suite

黑箱使用案例驗收測試套件，依據 [`USE_CASES.md`](./USE_CASES.md) 與 `design/panGOlin-framework_實作規範書.md` 實作，僅透過公開 API 測試。

## 執行方式

### 1. SQLite 快速模式（免外部服務）

```bash
go test -race -count=1 ./tests/usecases/...
```

穩定性驗證（R8）：

```bash
go test -race -count=3 ./tests/usecases/...
```

### 2. 三資料庫模式（SQLite + PostgreSQL 18.7 + MySQL 8.4）

啟動隔離 Compose 專案（避免干擾主工作區 `local_ci.py`）：

```bash
docker compose -p pangolin-uc -f deploy/compose/m1.yaml -f deploy/compose/m5-databases.yaml up -d --wait
```

設定環境變數後執行（設定 `PANGOLIN_UC_REQUIRE_ALL_ENGINES=1` 時缺任一引擎直接 FAIL）：

```bash
export PANGOLIN_TEST_POSTGRES_DSN="postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable"
export PANGOLIN_TEST_MYSQL_DSN="pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts?parseTime=true"
export PANGOLIN_UC_REQUIRE_ALL_ENGINES=1
go test -race -count=1 ./tests/usecases/...
```

### 3. 外部服務模式（NATS / Redis / S3 / SignalR）

可搭配 `deploy/compose/v04-infra.yaml`（`-p pangolin-uc-infra`）與 `PANGOLIN_TEST_NATS_URL`、`PANGOLIN_TEST_REDIS_ADDR`、`PANGOLIN_TEST_S3_ENDPOINT` 等環境變數執行可選整合與 sub-module 測試。
