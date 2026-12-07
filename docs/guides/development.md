# 開發與驗證指南

本指南為 panGOlin-framework 維護者的統一本機環境、整合測試與發布 Gate 操作手冊（整合原 M0–M7 階段指南）。產品版本以根目錄 [VERSION](../../VERSION) 為準，工具鏈版本固定於 [deploy/toolchain.json](../../deploy/toolchain.json)。

## 1. 固定工具鏈與本機環境

從 repository root 操作。固定版本：

- **Go** `1.27.4`
- **PostgreSQL** `18.7`
- **NATS JetStream** `2.15.3`
- **Goose** `3.30.0`、**sqlc** `1.31.1`（Windows 使用 `.cache/bin/sqlc.exe`，固定 Linux runner 使用 `.cache/linux-bin/sqlc`）
- **Node.js / npm**（用於 `examples/realtime/client` 官方 `@microsoft/signalr` 測試與 `docs/site/`）
- **Docker / Compose**（用於隔離資料庫／Broker 服務與固定 OCI Linux/amd64 `-race` runner）

啟動本機驗證前，確認測試用 ports（`15542`、`15543`、`14322`、`18180` 及生成物測試用的 `15642`、`18280`、`18281`）未被其他專案占用，並使用本次專用的 Compose project 名稱。

## 2. 日常開發與本地 CI

所有提交在推送前皆應透過 `scripts/local_ci.py` 完成本地驗證（預設使用原生 Linux ext4 Docker 容器）：

```powershell
# 一般程式／測試改動（Windows portability + Linux Docker 契約、Python 測試、Go build/vet/unit、CLI 交叉編譯）
python scripts/local_ci.py --mode fast

# 文件網站或範例改動（完整重現 docs.yml）
python scripts/local_ci.py --mode docs

# 發布設定或 tag 前檢查（完整重現 release.yml）
python scripts/local_ci.py --mode release

# 涉及真實資料庫／Broker／Coverage／Linux -race 或 ci.yml 改動
python scripts/local_ci.py --mode ci
```

啟用本機 pre-push hook：`git config core.hooksPath .githooks`。

基礎 Go 檢查：

```powershell
go build ./...
go vet ./...
go test ./...
```

修改任何納入受管 Runtime 範本的 production package（含其 `README.md`）後，同步更新範本 bundle 並檢查：

```powershell
python scripts/template_bundle.py
python scripts/template_bundle.py --check
```

## 3. 真實服務整合測試與雙平台發布 Gate

完整累積驗證與雙平台（`windows-amd64`／固定 OCI `linux-amd64` 含 `-race`）發布 Gate 由統一入口 `scripts/verify.py` 與 `scripts/linux_runner.py` 執行，支援 `--scope release`（核心 95 需求／532 情境）與 `--scope realtime`（含 SignalR 即時通訊 104 需求／593 情境）。

### 啟動隔離服務與設定環境變數

```powershell
./scripts/build-test-idp.ps1
$env:PANGOLIN_SOURCE_COMMIT = (git rev-parse HEAD).Trim()
docker compose -p pangolin-dev -f deploy/compose/m1.yaml -f deploy/compose/m5-databases.yaml up -d --build --wait --wait-timeout 120

$env:PANGOLIN_M1_ADMIN_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_M1_APP_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_M1_WORKER_DSN = 'postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_M1_NATS_URL = 'nats://127.0.0.1:14322'
$env:PANGOLIN_M1_ISSUER = 'http://127.0.0.1:18180'
```

> 以上帳密僅供隔離測試 fixture 使用。MySQL／SQLite 中立資料存取套件由 `./tests/database` 與 `persistence/sqlite` 一起驗證。

### 執行累積 Gate

```powershell
# 1. Windows 驗證
python scripts/verify.py verify --project pangolin-dev --scope realtime

# 2. 固定 OCI Linux/amd64 驗證（含完整 -race）
python scripts/linux_runner.py --project pangolin-dev --scope realtime

# 3. 雙平台同源 Gate 彙整與核對
python scripts/verify.py gate --commit <完整來源 SHA> --scope realtime
```

### Gate 強制項目

- **契約與盤點**：`scripts/contracts.py check` 驗證 A01–A104 契約映射、三組 Profile 適用性（`tenant-only`、`organization-enabled`、`replacement-contract`）、API snapshot 與依賴授權清單。
- **測試與演練**：Unit（含 `persistence/bob`、`modules/identity/oidc`、`platform/blob/s3`、`platform/cache/redis` 4 個可選子模組）、`-tags=integration`（含 `./tests/m2`、`./tests/m3`、`./tests/m4`、`./tests/m7`、`./tests/database` 與真三庫 `./tests/portability`）、分程序 API／Worker E2E、CLI 兩種 Profile 生成與 Compose 啟動、官方 `@microsoft/signalr` 三 Profile 雙節點 E2E，以及五項發布演練（`clean-rebuild`、`forward-upgrade`、`backup-restore`、`load-baseline`、`security-review`，詳見 [發布演練手冊](../runbooks/release.md)）。
- **七維度測試與提高後覆蓋率標準（`tests/quality/standard.json` + `scripts/test_quality_gate.py`）**：
  - **T1 單元與原始 Statement Coverage**：合併同源 Unit／Integration／插樁 E2E／CLI／Realtime E2E 的 atomic statement block 聯集，整體原始計數須達 **≥ 92.00%**，且全部手寫框架 production package（涵蓋 `domain`、`application`、`kernel`、`transport`、`persistence`、`security`、`tenancy`、`events`、`platform`、`modules`、`observability`、`tools/archguard`）逐一須達 **≥ 90.00%**（不平均百分比、不允許必跑案例 skip）。
  - **T2 原生模糊與不變量測試**：`--mode release` 必跑 `scripts/test_quality_gate.py --run-fuzz --fuzztime 1s`，驗證全倉 22 支 Go 原生 `Fuzz*` 目標無 panic／不變量破壞。
  - **T3 對抗式安全負向測試**：涵蓋跨租戶／跨 Scope 隔離、SQL `OR` 優先級注入、Impersonation 殘留清理、Deny 優先級、TOTP／Refresh／API Key／DeviceAuth 濫用、Audit 竄改／CSV 注入與 Webhook SSRF。
  - **T4 屏障併發、`-race` 與故障注入**：驗證單飛取消防毒化、CAS 競態、MySQL 無死鎖併發序列／稽核雜湊鏈與 UOW 故障復原。
  - **T5 真實三資料庫跨引擎測試**：透過 `./tests/database` 與 `./tests/portability` 在真實 PostgreSQL 18.7、MySQL 8.4（含 `utf8mb4_bin` 與 `ownerless` 觸發器）與 SQLite 驗證 29 區跨引擎與對抗邊界案例。
  - **T6 契約、架構護欄、獨立文件編譯與 E2E**：整合 `contracts.py`、`tools/archguard`、`check_docs_imports.py`（含獨立 `package example` Go 區塊編譯）、三語 Docusaurus 建置／版本驗證、分程序 E2E 與 5 項發布演練。
  - **T7 效能基準防退化**：透過 `scripts/test_quality_gate.py --run-bench` 編譯並冒煙執行全部 11 個 `Benchmark*` 套件（`-benchtime=1x`）。
- **來源與快取紀律**：正式 Verified Gate 必須為乾淨工作樹且兩平台來源 bytes SHA-256 完全一致；dirty run 僅供除錯（標記 `development-only`）。`scripts/local_ci.py` 支援分領域內容雜湊快取（`tree_sha` / `go_hash` / `docs_hash`）、單趟 `-race -covermode=atomic`、等價樹 `pre-push` 驗證章，以及 `--only <gate>`、`--pkg <pkg>`、`--keep-compose`、`--down-compose`、`--force` 局部除錯選項，避免對未變更範圍重複執行測試。

## 4. 清理隔離環境

保存 logs 後，僅清除本次專用 project 的 containers、network、volumes 與專用 runner 映像（不使用全域 prune）：

```powershell
docker compose -p pangolin-dev -f deploy/compose/m1.yaml -f deploy/compose/m5-databases.yaml logs --no-color > artifacts/dev-compose.log
docker compose -p pangolin-dev -f deploy/compose/m1.yaml -f deploy/compose/m5-databases.yaml down --volumes --rmi local
```

## 延伸閱讀

- [倉庫目錄指南](repository-layout.md)
- [v0.1.0 驗收證據總覽](../evidence/v0.1.0.md)
- [發布演練手冊](../runbooks/release.md)與[運維手冊](../runbooks/operations.md)
- [Root DI 開發指南](root-module-di.md)
