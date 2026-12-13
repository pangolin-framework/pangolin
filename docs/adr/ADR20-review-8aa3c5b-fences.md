# ADR20：8aa3c5b 複查修補——OIDC LinkID 實例圍欄、Blob 墓碑圍欄重驗與所有權確認、版本修剪交易墓碑與候選分支 CI 觸發

狀態：Accepted（2026-12-13）  
背景：對 `8aa3c5b35c0e98578cbceeb08d3e4cc4b5ba6972`（`v0.8.0-dev`）的外部複查（`A-01`–`A-07`）揭露 ADR18 在生命週期識別與兩階段墓碑收斂上的殘餘競態。本紀錄固定本次契約演進與資料庫遷移。

## 1. OIDC 連結實例識別（`LinkID`）與無角色登入圍欄（A-01、A-05）

- **問題**：
  1. `UpdateLinkSyncedRoles` 與 `DeleteLink` 僅以複合鍵 `(tenant_id, provider_id, provider_generation, external_subject)` 比對。當舊連結在回呼／解綁進行中先被解綁、再重新綁定至另一帳號（cross-account ABA）或同一帳號（same-account ABA），過期回呼會命中新連結並對舊帳號核發 Token 或污染新連結角色；過期解綁亦會誤刪新連結。
  2. 當 `Config.RoleStore == nil` 時，`syncGroupRoles` 提早返回 `nil`，完全繞過連結存活圍欄，導致解綁後的並發回呼仍可核發 Token。
- **決策**：
  - 新增跨三庫附加遷移 `4920009_oidc_link_id.sql`（PostgreSQL／MySQL／SQLite）：於 `external_links` 新增不可變 `link_id`（非空，同租戶唯一索引 `uq_identity_oidc_links_link_id (tenant_id, link_id)`）。既有歷史列明確回填為 `'legacy_' || <random-128bit>`。
  - `ExternalLink` 新增 `LinkID` 與 `RoleOrigin()`：新建立連結的角色來源附加 `:l:<sha256(LinkID)[:12]>`（最長 127 bytes ≤ `policy.MaxOriginLength` 128），使同一 subject 解綁再綁定的角色指派與舊實例補償撤權完全隔離；`legacy_` 升級列維持既有 `LinkRoleOrigin(providerID, generation, subject)` 相容，零歷史指派漂移。
  - `oidc.Store` 擴充並收緊為實例精確契約：新增 `VerifyLink(ctx, link ExternalLink) error`，並將 `UpdateLinkSyncedRoles(ctx, link ExternalLink, roles []string) error` 與 `DeleteLink(ctx, link ExternalLink) error` 改為同時比對 `(tenant_id, provider_id, provider_generation, external_subject, link_id, account_id)`（0 列匹配回傳 `ErrLinkNotFound`；`UpdateLinkSyncedRoles` 在 MySQL 0 變更列時以鎖定 current read 驗證同一 `link_id`＋`account_id`）。
  - `syncGroupRoles` 在 `RoleStore == nil` 時仍強制執行 `Store.VerifyLink(ctx, link)`（失敗呼叫 `uow.Fail` 並拒絕發 Token）。

## 2. Blob 墓碑圍欄重驗、上傳租約保護與未知結果清理所有權（A-02、A-03、A-06）

- **問題**：
  1. `CollectOrphans` 於 `ListOrphans` 讀取已到期墓碑後、執行實體 `Provider.Delete` 期間，上傳者可能透過 `AbandonUpload` 延長 `upload_lease_until` 晚到寫入圍欄；舊版無條件 `DeleteRecord(ctx, id)` 會直接抹除已被延長圍欄的墓碑。
  2. `MarkDeleting` 允許命中 `StateUploading` 並將 `upload_token`／`upload_lease_until` 清空，使進行中上傳失去晚到寫入圍欄，GC 可在 `Provider.Put` 仍進行時提前刪除紀錄。
  3. `CompleteUpload` 回傳非 `ErrStateConflict` 的結果未知錯誤（如網路斷線或 DB 逾時）時，底層交易可能已提交為 `StateStaged`，甚至已被後續交易 `Commit` 為 `StateCommitted`；舊版 `cleanupUpload` 無條件呼叫 `Provider.Delete` 可能刪除已提交物件的實體 bytes，或留下配額永久卡住的孤兒 `StateStaged` 列。
- **決策**：
  - `blob.MetadataStore` 新增 `FinalizeOrphan(ctx, id string, observedFence *time.Time, now time.Time) (bool, error)`：僅在 `state = 'deleting'` 且 `upload_lease_until` 與 `ListOrphans` 觀測到的圍欄一致（皆為 `NULL`，或 `<= now` 且等於 `observedFence`，PostgreSQL／MySQL 時間參數統一截斷至微秒精度對齊 `timestamptz`／`DATETIME(6)`）時才刪除墓碑列；若圍欄已被延長則保留墓碑供下一輪 GC 回收，且不計入 `GCReport.Deleted`。`DeleteRecord` 同步收緊為僅能刪除 `state = 'deleting' AND upload_lease_until IS NULL` 之無圍欄墓碑。
  - `MarkDeleting` 僅允許 `StateStaged` 與 `StateCommitted`（以及對既有 `StateDeleting` 冪等保留原圍欄）；對 `StateUploading` 一律回傳 `ErrStateConflict`，不清除租約與 token，亦不釋放配額。
  - `CompleteUpload` 轉為 `StateStaged` 時保留該次上傳的 `upload_token`（於 `Commit`、`Replace`、`MarkDeleting`、`ClaimExpiredOrphan`、`AbandonUpload` 時清除），並允許 `AbandonUpload` 以匹配的 `upload_token` 回收 `StateUploading` 或尚未被 `Commit` 的 `StateStaged` 列（同時釋放一次配額）。`cleanupUpload` 在 `AbandonUpload` 回傳任何非 `nil` 且非 `ErrNotFound` 錯誤（例如已被 `Commit` 回 `ErrStateConflict` 或 DB 離線）時立即返回、**絕不呼叫 `Provider.Delete`**，確保已提交物件的實體 bytes 永不因未知錯誤被誤刪。

## 3. ObjectVersioning × Blob 修剪交易墓碑與共享引用保護（A-04）

- **問題**：`modules/objectversioning/blob.PruneCleanup` 原在活躍 `ReadWrite` UOW 內於交易提交前直接呼叫 `c.Provider().Delete(ctx, storageKey)`。一旦外層業務交易回滾或提交失敗，資料庫版本紀錄與 `StateCommitted` Blob 列會回滾保留，但實體檔案已被不可逆刪除；此外，`Restore` 還原舊版會建立共享同一 `ObjectID`／`StorageKey` 的新版快照，修剪舊版時若未檢查剩餘版本引用會誤刪仍在使用中的實體 Blob。
- **決策**：
  - `Registry` 新增唯讀 `OverwritePolicy() OverwritePolicy`。
  - `PruneCleanup(registry *blob.Registry, versions ...*objectversioning.Service)` 強制要求活躍 `ReadWrite` UOW（`uow.Check(ctx, true)`），在同一交易內查詢該物件剩餘版本（`verSvc.List`），若仍有保留版本引用相同 `ObjectID` 或 `StorageKey` 則略過回收；否則僅在同一資料庫交易內呼叫 `c.MarkDeleting(ctx, oid)` 寫入持久化 `StateDeleting` 墓碑並釋放配額，**不在交易內執行任何實體 `Provider.Delete`**。
  - 任一步驟失敗一律呼叫 `uow.Fail(ctx, err)` 將外層 UOW 標為 `rollback-only`，即使 `objectversioning.Service.Prune` 統計 `Failed` 亦不會讓缺少墓碑的部分刪除被提交。實體 bytes 與墓碑列於交易確認提交後由背景 Worker `Registry.CollectOrphans` 安全冪等回收。

## 4. 候選分支（`candidate/**`）遠端 CI 觸發前置（A-07）

- **問題**：本倉庫不使用 PR 工作流；若未來在 GitHub 啟用 `deploy/develop-ruleset.json` 要求推送 `develop` 的目標 commit 先具備 4 個必要 status checks，既有 `.github/workflows/ci.yml` 與 `.github/workflows/docs.yml` 僅在 `main`／`develop` push 觸發，候選 merge commit 在進 `develop` 前無法先在遠端取得同 SHA 綠燈。
- **決策**：於 `.github/workflows/ci.yml` 與 `.github/workflows/docs.yml` 的 `on.push.branches` 加入 `'candidate/**'`，使維護者可先將不可變候選 SHA 推至 `candidate/<topic>` 取得完整 4 個遠端 checks 後，再 fast-forward `develop`。遠端 GitHub ruleset 仍需倉庫管理權限另行啟用，故 `tests/quality/governance.json` 誠實維持 `ACCEPTED` 而不宣稱 `ENFORCED`。
