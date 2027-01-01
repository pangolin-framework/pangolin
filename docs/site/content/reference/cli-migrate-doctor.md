---
title: 資料庫遷移：pangolin migrate
sidebar_label: migrate（資料庫遷移）
description: 完整說明 pangolin migrate create、部署用 go run ./cmd/migrate 與 pangolin migrate status 的工作流程、參數與常見錯誤排查。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

這一頁說明 CLI 生成專案的資料庫遷移工作流：`pangolin migrate create`、`go run ./cmd/migrate` 與 `pangolin migrate status`。

> **相關指令**：離線與實機健康檢查已拆至 **[環境健檢：`pangolin doctor`](cli-doctor.md)**；資料種子指令已拆至 **[資料種子：`pangolin seed`](cli-seed.md)**。
>
> **工作目錄提醒**：本頁所有指令一律在**生成專案根目錄**執行。

---

## 1. 建立遷移檔：`pangolin migrate create`

```text
pangolin migrate create NAME --module MODULE
```

| 參數／旗標 | 必填 | 說明 |
|---|---|---|
| `NAME` | 是（須在 flags 之前） | 遷移描述名稱，符合 `^[a-z][a-z0-9_]{0,47}$`（不可為 Go 保留字或 `main`） |
| `--module` | 是 | 已登記於 `pangolin.json` 的合法模組名稱 |

### 運作細節

- CLI 會掃描整個 `modules/` 目錄下既有 `.sql` 檔的前綴版本號，從全專案基準 **`5000000`** 往上取唯一單調遞增序號（第一支使用者遷移檔即為 `5000001_<name>.sql`），確保跨模組版本號全局唯一。
- 檔案建立於 `modules/<module>/migrations/<seq>_<name>.sql`，預設內容為前向安全 Goose 範本：
  ```sql
  -- +goose Up
  -- Add forward-only SQL, owner constraints, grants and FORCE RLS here.

  -- +goose Down
  SELECT 1;
  ```
- 若同一模組中已存在結尾為 `_<name>.sql` 的檔案，CLI 會直接拒絕（`migration already exists`）。

---

## 2. 實際部署資料庫遷移：`go run ./cmd/migrate`

> **關鍵安全邊界**：`pangolin` CLI 本身**不會**對資料庫執行 DDL；生成專案的 API 在啟動時也**只做唯讀相容性檢查（`CheckCompatibility`）**，永不自動跑 Migration。真正套用 Schema 變更請透過生成專案內建的部署入口 `cmd/migrate`。

`go run ./cmd/migrate` 會讀取環境變數 `PANGOLIN_MIGRATION_DSN`，在 PostgreSQL 全域 Session Advisory Lock 下依模組相依順序執行：
1. 內建平台遷移：`tenant`、`audit`、`scope`、`events`、`capacity`、`idempotency`、`bookstore` 與目前 Profile 遷移（含 `organization`）。
2. 所有在 `modules/<name>/migrations/*.sql` 內的新增使用者遷移（依 `pangolin.json` 的模組相依順序排列）。
3. 冪等地配置有界事件佇列配額（`ProvisionQueues`）。
4. 若傳入 `--seed` 旗標，則額外寫入**僅供本機 Disposable Demo 使用**的示範成員（`alice`）與 scope 種子資料（**正式環境請勿加 `--seed`**）。

---

## 3. 查詢資料庫遷移狀態：`pangolin migrate status`

```text
pangolin migrate status
```

- 透過 `PANGOLIN_MIGRATION_DSN` 唯讀查詢 `pangolin.goose_db_version` 表並按 `id` 排序印出每一筆已套用版本：
  ```text
  1000001 applied=true
  ...
  5000000 applied=true
  5000001 applied=true
  ```
- 若尚未執行過部署遷移，會回傳 `migration status unavailable; apply deployment migrations first`。

### 雙環境遷移操作範例

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. 為 catalog 模組建立新遷移骨架檔
pangolin migrate create add_catalog --module catalog

# （編輯 modules/catalog/migrations/5000001_add_catalog.sql 加入資料表、授權與 FORCE RLS）

# 2. 使用具備 DDL 權限的部署連線套用遷移（本機示範可選擇加 --seed）
$env:PANGOLIN_MIGRATION_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
go run ./cmd/migrate

# 3. 唯讀查詢 Goose Ledger 確認所有版本皆為 applied=true
pangolin migrate status
Remove-Item Env:PANGOLIN_MIGRATION_DSN
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. 為 catalog 模組建立新遷移骨架檔
pangolin migrate create add_catalog --module catalog

# （編輯 modules/catalog/migrations/5000001_add_catalog.sql 加入資料表、授權與 FORCE RLS）

# 2. 使用具備 DDL 權限的部署連線套用遷移（本機示範可選擇加 --seed）
export PANGOLIN_MIGRATION_DSN='postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
go run ./cmd/migrate

# 3. 唯讀查詢 Goose Ledger 確認所有版本皆為 applied=true
pangolin migrate status
unset PANGOLIN_MIGRATION_DSN
```

</TabItem>
</Tabs>

---

## 4. `pangolin migrate reconcile-rls` 與 `pangolin check`

- **`pangolin migrate reconcile-rls --mode=enforced|app_only [--dsn DSN]`**：在持有部署鎖下雙向切換既有 PostgreSQL 資料庫之 RLS 姿態（免重灌資料、保留原始正規 SHA-256 checksum），同步更新 `rls_posture`。
- **`pangolin check [--json]`**：由外部 CLI 直接執行 `EnforceAppArchitecture` AI 鐵籠、`EnforceModuleContracts`、`EnforceClockDiscipline`、`EnforceZeroEscapeBudget`、`CheckAuthzDesign`（非阻斷 `[ADVISORY]`，除非啟用 `"strictAuthzDesign": true`）與 `archguard_test.go` 反竄改檢查（亦已整合進 `pangolin doctor`）。

---

## 5. 常見錯誤與排查

| 錯誤訊息 | 原因 | 處置方式 |
|---|---|---|
| `registered --module required` | `--module` 未填或該模組不在 `pangolin.json` 中 | 先用 `pangolin module add` 註冊模組，或確認模組拼字 |
| `PANGOLIN_MIGRATION_DSN required` | 執行 `migrate status` 未設定 `PANGOLIN_MIGRATION_DSN` | 在目前終端設定 `PANGOLIN_MIGRATION_DSN` 後重試 |

## 下一步

- 套用遷移後驗證專案與實機環境：前往 **[環境健檢：`pangolin doctor`](cli-doctor.md)**。
- 依 Module DAG 執行冪等資料種子：前往 **[資料種子：`pangolin seed`](cli-seed.md)**。
- 輸出 OpenAPI 規格：前往 **[規格輸出：`pangolin generate openapi`](cli-openapi-upgrade.md)**。
