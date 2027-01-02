# 開發與驗證指南

本指南為 panGOlin-framework 維護者的統一本機環境、整合測試與發布 Gate 操作手冊。產品版本以根目錄 [VERSION](../../VERSION) 為準，工具鏈版本固定於 [deploy/toolchain.json](../../deploy/toolchain.json)。

## 1. 固定工具鏈與本機環境

從 repository root 操作。固定版本：

- **Go** `1.27.5`
- **PostgreSQL** `18.7`、**MySQL** `8.4`、**SQLite**（純 Go 驅動）
- **NATS JetStream** `2.15.3`
- **Goose** `3.30.2`、**sqlc** `1.31.1`（Windows 使用 `.cache/bin/sqlc.exe`，固定 Linux runner 使用 `.cache/linux-bin/sqlc`）
- **Node.js 22 / npm**（用於 `examples/realtime/client` 官方 `@microsoft/signalr` 測試與 `docs/site/`）
- **Docker / Compose**（用於隔離資料庫／Broker 服務與固定 OCI Linux/amd64 `-race` runner）

啟動本機驗證前，確認測試用 ports（`15542`、`15543`、`14322`、`18180` 及生成物測試用的 `15642`、`18280`、`18281`）未被其他專案占用，並使用本次專用的 Compose project 名稱。

## 2. 日常開發、快速檢查與遠端 CI

完整重型 CI（Linux `-race`、真三庫、覆蓋率、E2E、官方 SignalR client、5 項演練與三語系 Docusaurus）由 GitHub Actions Stage 1（`.github/workflows/ci.yml` + `.github/workflows/docs.yml`）統一執行。日常提交前先跑本機秒級檢查即可：

```powershell
# 1. 靜態契約、統一發布清單、範本同源與版本一致
python scripts/contracts.py check
python scripts/release_manifest.py --check
python scripts/template_bundle.py --check
python scripts/check_release_versions.py

# 2. 統一 Python 驗證閘門測試
python -m unittest discover -v -s tests/verification -p test_*.py

# 3. 基礎 Go 建置與單元測試
go build ./...
go vet ./...
go test -count=1 ./...
```

啟用本機 pre-push 發布安全鎖：`git config core.hooksPath .githooks`（< 2 秒完成，強制 `develop → rc → main` 流向、不可變 tag、雙線兩段式發版硬鎖與動態多模組／靜態版本檢查，不再要求推前先於本機重跑慢速 Docker CI）。

若需要在本機局部除錯特定關卡或真實資料庫整合測試，可按需使用 `scripts/local_ci.py`：

```powershell
# 局部除錯單一關卡或單一 Go 套件（支援 --keep-compose / --down-compose）
python scripts/local_ci.py --only go-linux-ci --pkg ./tests/portability --keep-compose
python scripts/local_ci.py --down-compose

# 按需在本機重現 docs.yml / release.yml / ci.yml
python scripts/local_ci.py --mode docs
python scripts/local_ci.py --mode release
python scripts/local_ci.py --mode ci
```

修改任何納入受管 Runtime 範本的 production package（含其 `README.md`）後，同步更新範本 bundle 並檢查：

```powershell
python scripts/template_bundle.py
python scripts/template_bundle.py --check
```

## 3. 真實服務整合測試與雙平台發布 Gate

完整統一累積驗證與雙平台（`windows-amd64`／固定 OCI `linux-amd64` 含 `-race`）發布 Gate 由單一入口 `scripts/verify.py` 與 `scripts/linux_runner.py` 執行，一次完整涵蓋全部 **104 項需求／602 個具名子情境**（含 SignalR 即時通訊 `RT-001`–`RT-009`）。

### 啟動隔離服務與設定環境變數

```powershell
./scripts/build-test-idp.ps1
$env:PANGOLIN_SOURCE_COMMIT = (git rev-parse HEAD).Trim()
docker compose -p pangolin-verify-dev -f deploy/compose/ci.yaml up -d --build --wait --wait-timeout 120

$env:PANGOLIN_M1_ADMIN_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_M1_APP_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_M1_WORKER_DSN = 'postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_M1_NATS_URL = 'nats://127.0.0.1:14322'
$env:PANGOLIN_M1_ISSUER = 'http://127.0.0.1:18180'
$env:PANGOLIN_DATABASE_POSTGRES_DSN = $env:PANGOLIN_M1_APP_DSN
$env:PANGOLIN_DATABASE_MYSQL_DSN = 'pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts'
```

> 以上帳密僅供隔離測試 fixture 使用。MySQL／SQLite 中立資料存取套件由 `./tests/database`、`./tests/portability` 與 `persistence/sqlite` 一起驗證。

### 執行統一累積 Gate

```powershell
# 1. Windows 驗證
python scripts/verify.py verify --project pangolin-verify-dev

# 2. 固定 OCI Linux/amd64 驗證（含完整 -race，使用 deploy/docker/Dockerfile.ci-runner）
python scripts/linux_runner.py --project pangolin-verify-dev

# 3. 雙平台同源 Gate 彙整與核對
python scripts/verify.py gate --commit <完整來源 SHA>
```

### Gate 強制項目

- **契約與盤點**：`scripts/contracts.py check` 與 `scripts/release_manifest.py --check` 驗證 A01–A104（602 子情境）統一映射（`tests/contract/verification.json`）、三組 Profile 適用性（`tenant-only`、`organization-enabled`、`replacement-contract`）、API snapshot 與依賴授權清單。
- **統一 Python 閘門**：單步 `python-gates` 執行 `tests/verification/` 全部 9 支回歸與閘門測試。
- **測試與演練**：Unit（含 8 個可選子模組）、`-tags=integration`（`./tests/integration/{flow,uow,isolation,resilience,cli,drills,realtime}` + `./tests/database` + 真三庫 `./tests/portability`）、分程序 API／Worker E2E、CLI 兩種 Profile 生成與 Compose 啟動、官方 `@microsoft/signalr` 三 Profile 雙節點 E2E（單一 `prepare-realtime` + `e2e-realtime` 步驟），以及五項發布演練（`clean-rebuild`、`forward-upgrade`、`backup-restore`、`load-baseline`、`security-review`，詳見 [發布演練手冊](../runbooks/release.md)），最終產生單份 `release-manifest.json` 與 `profile-evidence.json`。
- **七維度測試與覆蓋率標準（`tests/quality/standard.json` + `scripts/test_quality_gate.py`）**：
  - **T1 單元與原始 Statement Coverage**：合併同源 Unit／Integration／插樁 E2E／CLI／Realtime E2E 的 atomic statement block 聯集，整體原始計數須達 **≥ 92.00%**，且全部手寫框架 production package 逐一須達 **≥ 90.00%**（不平均百分比、不允許必跑案例 skip）。
  - **T2 原生模糊與不變量測試**：`release.yml` 必跑 `scripts/test_quality_gate.py --run-fuzz --fuzztime 1s`，驗證全倉 27 支 Go 原生 `Fuzz*` 目標無 panic／不變量破壞。
  - **T3 對抗式安全負向測試**：涵蓋跨租戶／跨 Scope 隔離、SQL `OR` 優先級注入、Impersonation 殘留清理、Deny 優先級、TOTP／Refresh／API Key／PubKeyAuth 濫用、Audit 竄改／CSV 注入與 Webhook SSRF。
  - **T4 屏障併發、`-race` 與故障注入**：驗證單飛取消防毒化、CAS 競態、MySQL 無死鎖併發序列／稽核雜湊鏈與 UOW 故障復原。
  - **T5 真實三資料庫跨引擎測試**：透過 `./tests/database` 與 `./tests/portability` 在真實 PostgreSQL 18.7、MySQL 8.4 與 SQLite 驗證跨引擎與對抗邊界案例。
  - **T6 契約、架構護欄、獨立文件編譯與 E2E**：整合 `contracts.py`、`tools/archguard`、`check_docs_imports.py`、三語 Docusaurus 建置／版本驗證、分程序 E2E 與 5 項發布演練。
  - **T7 效能基準防退化**：透過 `scripts/test_quality_gate.py --run-bench` 編譯並冒煙執行全部 15 個 `Benchmark*` 套件（`-benchtime=1x`）。

## 4. 清理隔離環境

保存 logs 後，僅清除本次專用 project 的 containers、network、volumes 與專用 runner 映像（不使用全域 prune）：

```powershell
docker compose -p pangolin-verify-dev -f deploy/compose/ci.yaml logs --no-color > artifacts/dev-compose.log
docker compose -p pangolin-verify-dev -f deploy/compose/ci.yaml down --volumes --rmi local
```

## 延伸閱讀

- [倉庫目錄指南](repository-layout.md)
- [v0.11.1 驗收證據總覽](../evidence/v0.11.1.md)
- [v0.11.0 驗收證據總覽](../evidence/v0.11.0.md)
- [v0.10.0 驗收證據總覽](../evidence/v0.10.0.md)
- [v0.9.2 驗收證據總覽](../evidence/v0.9.2.md)
- [v0.9.1 驗收證據總覽](../evidence/v0.9.1.md)
- [v0.9.0 驗收證據總覽](../evidence/v0.9.0.md)
- [v0.8.5 驗收證據總覽](../evidence/v0.8.5.md)
- [v0.8.3 驗收證據總覽](../evidence/v0.8.3.md)
- [v0.8.2 驗收證據總覽](../evidence/v0.8.2.md)
- [發布演練手冊](../runbooks/release.md)與[運維手冊](../runbooks/operations.md)
- [Root DI 開發指南](root-module-di.md)
