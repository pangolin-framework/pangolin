# 07　SQLite 父交易持有寫鎖時，讓 RequiresNew 寫入快速失敗

**已重現鎖等待** · 建議版本 v0.9.0 · 破壞性 是

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

SQLite 是下游預設內嵌資料庫。父交易寫入後同步等待子交易，子交易又在等待父交易釋放寫鎖，請求會白等約 5 秒。需要可辨識、可預期的快速失敗。

## 查證與差異

[SQLite 連線設定](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/sqlite/resource.go#L123-L131) 在未指定時帶入 5000 ms。[Open](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/sqlite/resource.go#L169-L174) 為非 Memory 模式建立 writeSem。[Begin](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/sqlite/resource.go#L221-L239) 在相同資源已標記時略過重取 semaphore，仍另起交易。

**標記存在不代表已持有 SQLite 寫鎖。** 父交易只是 ReadWrite 且尚未寫入時，子先寫可成功，父回滾也不影響子提交。[既有檔案型測試](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/sqlite/resource_test.go#L469-L501) 本次重跑通過。[Wrap](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/persistence/sqlite/resource.go#L250-L266) 也未建立同樣的 semaphore。不能將這些情境一概拒絕。

[實作規範 §5](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/design/panGOlin-framework_實作規範書.md) 的 UOW-009、UOW-013、A23、A27 要求獨立資源並拒絕 Savepoint。現有期限內等待符合已述鎖等待語意。此項要求縮短可判定的衝突，採下游提出的第二個選項。Savepoint 會改變父回滾後的結果，不能透明替代 RequiresNew。

## 重現方式

1. 用檔案型 SQLite，池上限至少 2、確認 `PRAGMA busy_timeout` 為 5000。建立只有主鍵的空測試表。
2. 同一 Resource 與 binding 下啟動可寫父 UOW，插入 1。同步呼叫可寫 RequiresNew，子期限 8 秒，子嘗試插入 2。從呼叫 Within 前計時至返回。
3. 父捕捉子錯誤後插入 3 並提交。另開連線確認只有 1、3。對照組交換寫入順序，子先提交後讓父回滾。
4. 修復後在原 worktree 執行 `go test -count=1 -v -tags=integration ./tests/database -run '^TestSQLiteParentWriter$'`。修復前的 PoC （5ffe763，相關 production 程式與 v0.8.5 相同）測得 5.028 秒後底層 `SQLITE_BUSY`，子 Within 回傳 `UOW_ROLLED_BACK`。子期限 150 ms 時約 150 ms 失敗。另一 writer 約 35 ms 後能釋鎖時，全域 busy_timeout 設零成功 0/7，設 100 或 5000 ms 均成功 7/7。這些數字只描述本機舊基線。

## 期望行為

對可確認由相同資源的祖先交易持有寫鎖、子寫入無法進展的情境，於 100 ms 內拒絕並提供穩定、可用 errors.Is／As 辨識的原因。保留子交易獨立性及父交易捕捉後繼續的能力。無法確認的外部競爭仍遵守原期限與 busy_timeout。

## 驗收條件

- [ ] 真實 SQLite 父先寫後，以至少兩條連線及預設等待設定，從呼叫至子失敗小於 100 ms。斷言具體錯誤類別、父可提交且子無資料，不靠縮短測試 deadline 達標。
- [ ] 父未寫、子先寫後父回滾，子提交仍存在。Required 共用交易、唯讀子操作及一般跨請求短暫競爭沒有被誤拒。
- [ ] 覆蓋多層祖先、取消、池上限 1 與另一 Resource。區分等連線、等鎖、實際 SQL 失敗，驗證 semaphore 及連線可再次取得。
- [ ] SQLite README 明列 Open、Wrap、Memory 的適用範圍、錯誤處理和不支援 Savepoint 的界線。三庫回歸確認 PostgreSQL、MySQL 的獨立交易語意不變。

## 影響範圍

SQLite Resource、受控 SQL 寫入記錄、UOW 原因傳遞、SQLite README 與跨庫交易測試。

## 相容性說明

API 簽名與提交語意可維持。現有呼叫端可能仰賴等待、callback 已執行或可取得底層 SQLITE_BUSY。提前返回及新增錯誤分類會改變這些可觀察結果，列為行為變更。
