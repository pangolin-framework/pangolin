---
title: 選擇版本與安全升級指南
description: 說明如何固定 panGOlin 版本依賴、升級前的標準檢查，以及透過 pangolin upgrade 安全升級生成專案。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **你在架構中的位置**：`版本治理與維護` **`[ 鎖定正式版本 Tag → 預覽升級影響（upgrade plan）→ 備份遷移 → 驗證與回滾預案 ]`**

本文件對應 **panGOlin v0.3.0-dev** 開發線（已發布的 `v0.2.0` 與 `v0.1.0` 完整文件保留於頁首版本選單中）。未來發布新版本後，歷史版本文件與程式碼範例將會凍結保留。

---

## 從 `v0.2.0` 升級至 `v0.3.0`：重要缺陷修正與新遷移

:::tip[New in v0.3.0]
`v0.3.0` 除新增身分認證與 API 治理模組外，亦完整修復 `v0.2.0` 程式碼審計發現的 18 項核心缺陷（`PGL-001`–`PGL-018`），涵蓋高併發容量背壓、UOW 資源回收、樂觀鎖溢位、DataFilter 安全邊界、SQLite 併發與 `archguard` 繞過防堵。
:::

| 領域 | 修正的 `v0.2.0` 缺陷與強化行為 | 升級注意 |
|---|---|---|
| **Outbox／Inbox／Jobs 併發容量背壓**（`events/database`、`platform/jobs/database`） | 修正 `v0.2.0` 在多工併發寫入時以 `COUNT(*)` 判斷容量可能導致超收的競態；改採獨立 $O(1)$ `queue_counters` 原子行鎖控制配額並於 `Purge`／終態時同步回收，三資料庫（PostgreSQL／MySQL／SQLite）一致生效 | 須套用新遷移 **`3200003_events_capacity.sql`** 與 **`4000002_jobs_capacity.sql`** |
| **UOW `Begin` 異常資源回收與 Typed-Nil 防護**（`persistence/uow`） | 修正自訂 `Resource.Begin` 回傳錯誤但同時帶出已開啟 `Transaction`、或回傳 Go typed-nil interface 時可能發生的連線洩漏與 panic；現在一律於有界 `CleanupTimeout` 內自動 `Rollback`／`Release` | 無破壞性變更，自動生效 |
| **樂觀鎖版本溢位防護**（`domain`、`persistence/database`） | 新增 `domain.ErrVersionOverflow` 與 `domain.ValidateNextVersion`，防止 `Version == math.MaxInt64` 遞增時靜默溢位為負數 | `NextVersion` 遇溢位改回 `ErrVersionOverflow` |
| **DataFilter 嚴格型別與安全邊界保護**（`persistence/datafilter`） | 淘汰 `v0.2.0` 依賴型別名稱字串的啟發式判斷，改以顯式 `datafilter.RegisterProtected[F]()`、內嵌型別遞迴檢查與能力介面契約鎖定 `scope`／`tenancy`／`database.Owner`；拒絕多層指標（`**T`）與非具名型別，且不再誤擋名稱含 `tenant` 的合法業務型別 | 若有自訂安全邊界型別，請於初始化註冊 `datafilter.RegisterProtected[T]()` |
| **SQLite 連線池預設強化**（`persistence/sqlite`） | 檔案型 SQLite 自動附加 `_pragma=busy_timeout(5000)` 與 `_pragma=journal_mode(WAL)`（保留強制 `foreign_keys(1)`），消除並發讀寫立即回傳 `SQLITE_BUSY` 的問題 | 呼叫端可透過 DSN 參數覆寫 `busy_timeout`／`journal_mode`，但不可關閉 `foreign_keys` |
| **`tools/archguard` 語意強化與權限碼檢查** | 強化 import 別名與函式值追蹤、過濾 SQL 註解並要求 `deleted_at` 必在 `WHERE`/`ON` 條件子句內（防堵 `SELECT deleted_at` 與註解偽裝繞過）、強制逃生註解須帶非空 `reason=...`，並新增 `DefinedPermissions` 未定義權限碼檢查（`PERMISSION_UNDEFINED`） | 既有逃生註解若缺少 `reason=...` 需補上明確理由 |
| **`kernel/vfs` Typed-Nil 防護與資料競爭修復** | `MountLayer` 攔截 typed-nil `fs.FS` 防止執行期 panic；同步修復 `kernel/module` 與 `security/keyring` 併發測試資料競爭，並補齊 8 項核心效能基準測試（`Benchmark`） | 無破壞性變更 |

### `v0.3.0` 新增框架資料庫遷移編號一覽

- **核心容量修復（既有專案升級必裝）**：`3200003_events_capacity.sql`（`events/database`）、`4000002_jobs_capacity.sql`（`platform/jobs/database`）
- **新選用模組（依啟用項目安裝）**：`4200001_keyring.sql`、`4300001_permissions.sql`、`4300002_settings.sql`、`4400001_identity.sql`、`4400002_identity_oidc.sql`、`4500001_apikey.sql`、`4600001_deviceauth.sql`（應用自身遷移仍自 `5000000` 起算）

---

## 1. 如何穩定固定依賴？

- **標準 Go 專案**：透過 `go get github.com/pangolin-framework/pangolin@v0.3.0`（或目前穩定版 `@v0.2.0`）在 `go.mod` 固定具體發行版本，並將 `go.mod` 與 `go.sum` 一同納入版本控制，確保團隊與 CI 使用完全一致的相依版本。
- **CLI 生成專案**：確保安裝的 `pangolin` CLI（`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.3.0`）、內附 `framework/` 與 `runtime-manifest.json` 維持同版一致；升級時一律透過目標版本的 `pangolin upgrade` 完成三路比對與雜湊驗證。

---

## 2. 升級任何應用前的 4 項標準檢查

1. 核對目標版本文件與 API／必要設定差異（並確認**事件 `SchemaVersion` 與框架版本獨立**——升級框架絕不可原地改寫既有事件格式）。
2. 先在隔離測試環境更新依賴並執行完整測試套件。
3. 確認資料庫 Schema 相容性；若有結構變更，務必先依[備份、還原與升級檢查](../platform/backup-restore.md)建立並驗證備份。
4. 確認回滾預案後，先跑部署遷移，再滾動更新 API 與 Worker。

---

## 3. CLI 生成專案的安全升級工作流（`pangolin upgrade`）

對於以 `pangolin new` 建立的專案，框架提供「**先預覽、零靜默覆寫、自動備份、可驗證回滾**」的四步升級流程（使用目標版本的同源 CLI 於生成專案根目錄執行；完整參數、預期輸出與回滾命令見[規格與升級 CLI 手冊](cli-openapi-upgrade.md)）：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 步驟 1：只讀預覽版本差異與逐檔變更分類（零寫入）
pangolin upgrade plan

# 步驟 2：只讀乾跑檢查衝突與缺檔；有衝突回非零結束碼（零寫入）
pangolin upgrade --dry-run

# 步驟 3：無衝突時安全套用新版 framework/ 與 manifest（自動備份至 .pangolin-backup/<UTC>/）
pangolin upgrade runtime

# 步驟 4：只讀驗證版本、全部 checksum，並以 -mod=readonly 執行 build / test / vet
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 步驟 1：只讀預覽版本差異與逐檔變更分類（零寫入）
pangolin upgrade plan

# 步驟 2：只讀乾跑檢查衝突與缺檔；有衝突回非零結束碼（零寫入）
pangolin upgrade --dry-run

# 步驟 3：無衝突時安全套用新版 framework/ 與 manifest（自動備份至 .pangolin-backup/<UTC>/）
pangolin upgrade runtime

# 步驟 4：只讀驗證版本、全部 checksum，並以 -mod=readonly 執行 build / test / vet
pangolin upgrade verify
```

</TabItem>
</Tabs>

### 看懂 `plan` 的 7 種三路比對分類

| 分類 | 代表狀態（Base / Local / Target） | `upgrade runtime` 行為 |
|---|---|---|
| `unchanged` | 三者完全一致 | 保持不動 |
| `update` | 你沒改過此檔，新版有更新 | 安全更新至目標版 |
| `keep` | 你本地內容已與新版一致 | 保留本地檔案 |
| `add` | 新版新增的受管檔案 | 自動補入 |
| `remove` | 基準版有、你沒改過、目標版已移除 | 安全移除 |
| `conflict` | 你與目標版都改過此檔，或你刪除了有差異的受管檔 | **拒絕套用**，僅列出路徑與 SHA-256（不洩漏檔案內容），絕不靜默覆寫 |
| `missing` | 基準版與目標版相同，但你本地刪除了此受管檔 | **拒絕套用**，提示補回或處理 |

- 若 `runtime` 帶來新的 SQL Migration，升級並驗證完成後請執行 `go run ./cmd/migrate`，再啟動 API。
- 若套用中途出錯，CLI 會自動嘗試從 `.pangolin-backup/<UTC>/` 還原並附上明確的回滾指令（Windows PowerShell 與 Bash 手動還原步驟見[規格與升級 CLI 手冊](cli-openapi-upgrade.md#3-自動回復與手動回滾)）。
- **仍須人工審查的項目**：`plan` 摘要中的 API／Migration／設定數量變化僅供分類參考，DB Migration、事件 Schema 相容性、Profile 切換與第三方相容性仍須工程師人工 Review。

### 組織 Profile 不可靠改設定檔切換
`tenant-only` 與 `organization` 擁有不同的依賴圖與資料庫 Schema，不能只改 `pangolin.json` 切換。既有專案啟用組織須執行[前向遷移與 Inventory 檢查](../data/migrations.md)；API 啟動若發現資料庫 Profile 不符會直接拒絕 Ready。
