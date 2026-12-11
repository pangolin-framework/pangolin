# ADR17：審查缺陷的原子性、授權來源與升級邊界

狀態：Accepted，適用 `0.8.0-dev`；實際驗證狀態由同來源證據決定。

依據實作規範 §5、§6、§7、§8、§9.4、§13 的既有交易、隔離與故障契約，修正 e265749 審查列出的 N-01–N-09。這些修正沒有放寬已發布的契約。

- Blob 的 GC 在任何有效 UOW 內先拒絕，再接觸外部儲存。metadata store 可以選擇提供 `Replace(ctx, old, staged, preserve, now)` 原子能力；內建記憶體及三庫 store 均實作。獨立呼叫 Overwrite 時缺少此能力會拒絕，舊 store 仍可在明確業務交易內使用既有介面。Replace 驗證 owner、舊 committed 狀態、新 staged 狀態及期限，metadata 與配額同交易更新。晚到上傳的實體清理失敗會恢復可重試的 deleting tombstone。
- OIDC Store 新增 `CompareAndSwapProvider`，以 expected generation 的條件更新作為信任輪替線性化點；衝突回傳 `ErrConflict`，呼叫端重新讀取後再作明確決策。每個外部 subject 使用 `LinkRoleOrigin` 產生獨立、固定長度來源。解除連結先清該來源，成功後才刪 link；仍有 link 時禁止刪 provider。manual 與其他 subject 的來源不被一併刪除。
- 舊 role assignment 無法推斷 manual／IdP 來源。使用者選擇阻擋有歧義的升級，須以 operator-reviewed `legacy_role_origins` 明確對帳。一個舊指派可以列出多個來源；不自動把舊 IdP 角色改成 manual。已發布的 v0.7.1 不含 `4920005`，因此修改的是尚未發布的開發 migration。已試用舊開發 checksum 的資料庫須明確處理，禁止自動重設 ledger。
- Origin set 同步先建立並鎖定穩定 `(owner, principal, origin)` 列，再讀取空集合或現有 assignment；新增 `4920006` migration。新 PostgreSQL `4920007` 僅授予 worker 排程下一個 Job 所需的 INSERT 欄位權限，讓 Inbox 處理可在同一交易建立 timeout；不授予修改既有 owner 欄位的權限。
- PostgreSQL app role 同時拒絕 tenant 資料表上的全域 permissive policy 及可切換到該角色的 membership。沒有 tenant 資料的容量 counter 不屬於業務隔離資料表。
- Webhook 基礎設施短交易在 MySQL 使用 Read Committed 配合 row lock、SKIP LOCKED 及 lease token 條件更新，避免預設 Repeatable Read 的 queue scan gap lock deadlock；不自動重試業務 UOW。

驗證入口：[UC 清單](../../tests/usecases/manifest.json)、[追溯登錄](../../tests/quality/invariants.json)、`scripts/usecase_evidence.py`、`scripts/history_regressions.py`、`scripts/regression_mutations.py`。公開 API baseline 更新只包含此決策所需的原子 Replace 能力及說明變更。

直接呼叫 database Store.Replace 的錯誤也會標記所在 UOW rollback-only，避免呼叫端捕捉錯誤後提交部分替換。釋放配額使用鎖定列的持久化 size_bytes，不信任傳入 Object 的大小；`UC-BLB-10` 在三庫保留修補前失敗與修補後通過的證據。
