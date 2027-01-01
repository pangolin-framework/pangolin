---
title: 環境健檢：pangolin doctor
sidebar_label: doctor（環境健檢）
description: 完整說明 pangolin doctor 離線靜態檢查與 pangolin doctor --live 實機環境檢查項目、預期輸出與常見錯誤排查。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

```text
pangolin doctor [--live]
```

`doctor` 嚴格區分「離線靜態檢查」與「實機環境檢查」，兩者都**只做唯讀驗證、絕不自動啟動 Docker Compose，也絕不回顯 DSN 機密內容**。

> **相關指令**：資料庫遷移指令請見 **[資料庫遷移：`pangolin migrate`](cli-migrate-doctor.md)**；資料種子指令請見 **[資料種子：`pangolin seed`](cli-seed.md)**。
>
> **工作目錄提醒**：本頁所有指令一律在**生成專案根目錄**執行。

---

## 1. 離線健檢（預設：`pangolin doctor`）

依序檢查下列項目（逾時上限 2 分鐘）：

| 輸出項目 | 檢查內容 | 失敗時常見原因 |
|---|---|---|
| `[PASS] project files` | `pangolin.json` 合法且版本與 CLI 相容、`go.mod` 與 `modules/registry.go` 均為一般檔案 | 不在專案根目錄，或關鍵專案檔案遺失／變成符號連結 |
| `[PASS] runtime manifest` | `framework/go.mod` 存在，且 `runtime-manifest.json` 內每一個受管檔案的 SHA-256 皆與本地 `framework/` 一致 | 手動修改了 `framework/` 內檔案，或 `runtime-manifest.json` 損毀 |
| `[PASS] go build ./...` | 以 `go build -mod=readonly ./...` 完整編譯整個專案，並驗證 `go.mod` 與 `go.sum` 在編譯前後位元組完全未變動 | 程式碼編譯錯誤，或 `go.mod`／`go.sum` 尚未 tidy |
| `[PASS] archguard check` / `[PASS] archguard` | 呼叫 `pangolin check`（`archguard` AI 鐵籠、`archguard_test.go` 防竄改檢查與非阻斷 `CheckAuthzDesign` `[ADVISORY]` 提示；`"strictAuthzDesign": true` 時會轉為失敗） | 出現違規規則、逃生註解超標或 `archguard_test.go` 遭停用／修改 |
| `[SKIP] database, requires --live` | 明確告知離線模式略過資料庫連線檢查 | — |
| `[SKIP] migrations, requires --live` | 明確告知離線模式略過遷移 Ledger 檢查 | — |

---

## 2. 實機健檢（`pangolin doctor --live`）

先通過全部離線靜態檢查，再逐項執行以下 5 項實機檢查（所有檢查皆設 3–5 秒有界逾時，全部項目皆會跑完並列出逐項結果）：

| 輸出項目 | 實際檢查動作 | 所需環境變數／前置 |
|---|---|---|
| `[PASS] compose state` | 執行 `docker compose ps --format json`，確認專案內 `api` 服務處於 `running` 狀態 | Docker Compose 服務已透過 `docker compose up -d` 啟動 |
| `[PASS] database connection` | 以 `pgx` 連線並 `Ping` 資料庫（5 秒逾時） | `PANGOLIN_DSN`（最小權限應用帳號） |
| `[PASS] migration ledger` | 查詢 `pangolin.goose_db_version`，確認至少有一筆 `is_applied = true` | `PANGOLIN_MIGRATION_DSN` |
| `[PASS] API /livez` | `GET <API_URL>/livez` 回傳 HTTP `2xx`（3 秒逾時） | `PANGOLIN_API_URL`（未設則用 `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}`） |
| `[PASS] API /readyz` | `GET <API_URL>/readyz` 回傳 HTTP `2xx`（3 秒逾時） | 同上 |

全部通過後結尾印出 `[PASS] doctor --live`；若有任一失敗則印出對應 `[FAIL]` 行並回傳 `doctor --live completed with failures`（非零結束碼）。

---

## 3. 雙環境健檢操作範例與預期輸出

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. 離線靜態健檢（不需啟動 Docker 或設定 DSN）
pangolin doctor

# 2. 啟動服務後執行實機健檢
$env:PANGOLIN_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
$env:PANGOLIN_MIGRATION_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
$env:PANGOLIN_API_URL = 'http://127.0.0.1:18281'
pangolin doctor --live

# 清除目前視窗的示範環境變數
Remove-Item Env:PANGOLIN_DSN, Env:PANGOLIN_MIGRATION_DSN, Env:PANGOLIN_API_URL
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. 離線靜態健檢（不需啟動 Docker 或設定 DSN）
pangolin doctor

# 2. 啟動服務後執行實機健檢
PANGOLIN_DSN='postgres://pangolin_app:local-app-only@127.0.0.1:15642/pangolin_m0?sslmode=disable' \
PANGOLIN_MIGRATION_DSN='postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable' \
PANGOLIN_API_URL='http://127.0.0.1:18281' \
  pangolin doctor --live
```

</TabItem>
</Tabs>

### 預期輸出（`doctor --live` 全綠）

```text
[PASS] project files
[PASS] runtime manifest
[PASS] go build ./...
[PASS] archguard check
[PASS] archguard
[PASS] compose state
[PASS] database connection
[PASS] migration ledger
[PASS] API /livez
[PASS] API /readyz
[PASS] doctor --live
```

---

## 4. 常見錯誤與排查

| 錯誤訊息 | 原因 | 處置方式 |
|---|---|---|
| `[FAIL] runtime manifest: bundled runtime checksum mismatch` | `framework/` 下有檔案被手動改動 | 還原 `framework/` 修改；切勿直接編輯受管 Runtime，升級請走 `pangolin upgrade` |
| `[FAIL] compose state: Docker Compose is unavailable or no running project service returned` | Compose 尚未啟動，或 `api` 容器已退出 | 執行 `docker compose ps` 與 `docker compose logs api migrate` 排查 |
| `[FAIL] API /readyz: HTTP 503` | API 存活但資料庫連線或啟動相容性尚未就緒 | 確認 PostgreSQL 健康與 `go run ./cmd/migrate` 已完成 |

## 下一步

- 執行冪等初始資料種子：前往 **[資料種子：`pangolin seed`](cli-seed.md)**。
- 輸出 OpenAPI 規格：前往 **[規格輸出：`pangolin generate openapi`](cli-openapi-upgrade.md)**。
