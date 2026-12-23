# 01　提供 Ent 的 UOW 轉接層與公開欄名介面

**功能缺口** · 建議版本 v0.10.0 · 破壞性 否

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

既有服務使用 Ent，想讓一筆請求中的實體變更、設定與必要稽核共用同一個 UOW。下游表示約 130 行自製 driver 已能讓三者一起回滾，但必須對游標做型別斷言。未提供該 driver，這部分是下游觀察。

## 查證與差異

- [database.Rows 與 Executor](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/database/contracts.go#L420-L453) 的 `Rows` 只有 Next、Scan、Close、Err。Executor 不暴露底層連線與交易控制權，仍可透過 [Current](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/database/contracts.go#L477-L489) 在同一交易執行 SQL。缺口是沒有官方 Ent driver 和穩定的欄位中繼資料契約。
- [SQL 游標](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/database/sql.go#L713-L722) 與 [pgx 游標](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/postgres/resource.go#L228-L240) 已匯出 `Columns()`。[Bob](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/bob/executor.go#L85-L105) 也用私有介面取欄名。公開的中立介面沒有承諾 `Columns` 或 `ColumnTypes`。目前未找到官方 Ent 轉接套件或 Ent 模組依賴。
- [寫入結果](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/database/sql.go#L560-L567) 有 LastInsertID。[PostgreSQL 中立轉接](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/postgres/neutral.go#L66-L101) 的 Exec 只回影響列數。三庫取 ID 的驗收需分開。

## 重現方式

1. 在有效的 ReadWrite UOW 內以 `database.Current(ctx)` 執行 `Query(ctx, "SELECT 1 AS sample")`，讓變數的靜態型別保持 `database.Rows`。
2. 呼叫 `rows.Columns()` 無法編譯。改斷言 `interface{ Columns() ([]string, error) }` 才能取得內建游標的欄名。關閉游標並檢查 Err。
3. 以 Ent 自有連線池和 UOW 分別新增兩筆，再讓 UOW 返回錯誤。比較兩邊的持久化結果。這是供下游重現的對照，倉庫內未包含其 Ent schema。

## 期望行為

在 `persistence/ent` 或同等選用套件提供官方 Ent `dialect.Driver`，按每次操作的 context 取得受控 Executor。讀取走 Query，回傳列的寫入走 QueryWrite，其他寫入走 Exec。不可單憑 SQL 第一個字判定唯讀。無法確定意圖時不得放寬寫入限制。無 UOW 時由 [uow.Check](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/uow/manager.go#L188-L196) 拒絕。

公開可選欄名介面，另評估可選 ColumnTypes 並說明支援範圍。說明 `client.Tx` 在既有 UOW 內遵守 Required。內層 Commit 不提前提交，Rollback 或子失敗須讓根不能提交。單純把兩者都變成空操作會遺失回滾語意。

## 驗收條件

- [ ] PostgreSQL、MySQL、SQLite 各以真實 Ent client 與 Current、Settings、必要 Audit 混寫，提交後全部可見，回滾後全部消失。由獨立連線對帳。
- [ ] PostgreSQL、SQLite 驗證 INSERT RETURNING，MySQL 驗證 Exec 回傳的自增 ID。取得的 ID 與資料庫相符。
- [ ] UOW 外讀寫回傳可辨識的 `UOW_REQUIRED`。唯讀範圍拒絕一般寫入及 RETURNING。內層 Rollback 被捕捉後根仍回滾。
- [ ] 測試欄名順序、別名、缺少中繼資料、掃描失敗及關閉後釋放占用。文件列出支援的 Ent 版本、交易與可選能力限制。

## 影響範圍

新轉接套件、中立 Rows 能力、兩種底層游標及 Bob 相容性。應用端沿用既有 Ent 模型，不需接觸 `*sql.Tx`。

## 相容性說明

建議另設可選介面與依賴，維持現有 Rows 實作者及未採用 Ent 的專案可編譯。直接擴充 Rows 會破壞第三方實作者。
