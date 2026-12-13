# ADR18：設定 revision、provider incarnation、link fence 與晚到寫入 tombstone

狀態：Accepted，適用 `0.8.0-dev`；實際驗證狀態由同來源證據決定（[review-5a4ca2e](../evidence/review-5a4ca2e.md)）。

依據實作規範 §5、§7、§9 與 §13，修正 5a4ca2e 外部複查列出的 M-01–M-07。M-08 需要遠端維護者權限，不在本決策內完成。

## 決策

- **測試容量（M-01）**：UC fixture 的 PostgreSQL role pool 固定 `MaxConns = 12`，不再隨 runner CPU 數變動（pgxpool 預設 `max(4, NumCPU)`，4 vCPU runner 只有 4 條）。depth 案例先檢查容量足以容納「根 + MaxRequiresNewDepth」，再以連線計數證明拒絕發生在 Begin 之前。產品 pool 預設與 depth 判斷不變；不延長 timeout、不放寬斷言。
- **設定 revision（M-02）**：`ProviderConfig.Revision` 是整份設定的樂觀並行 token，每次成功寫入遞增；`Generation` 只在信任（issuer／client）輪替時改變。`UpsertProvider`／`RotateProviderTrust` 採整份取代語意，建立時 `Revision=0` 且無 `Incarnation`，更新必須回傳讀到的 `Revision` 與 `Incarnation`，否則 `ErrConflict`。`Store.CompareAndSwapProvider(ctx, p, expectedRevision)` 以 `revision`＋`incarnation` 條件更新為線性化點，並保留「generation 只能不變或加一」的防線；revision 已達 `MaxInt64` 時 fail closed。因 revision 每次都改變，MySQL changed-rows 不會把相同值更新誤判為衝突。`DBStore.UpsertProvider` 是不比對快照的管理寫入，但仍推進 revision、保留 incarnation。
- **Provider incarnation（M-06）**：建立 provider 列時產生不重用的隨機 `Incarnation`（128 bit）。`AuthState`、`LinkTicket` 綁定 `ProviderIncarnation`，callback、create／bind 與管理 CAS 都比對它；同 ID 刪除後重建即為不同 provider，舊 pending state、ticket 與管理快照一律拒絕。`LinkRoleOrigin` 不納入 incarnation：provider 只能在沒有 link 時刪除，link 只在其 origin 撤權後刪除，而下一點的 fence 保證任何 origin 授權不會比 link 活得久，因此重建後重用 origin 字串不帶殘留權限。
- **Link fence（M-03）**：callback、create／bind、unbind 的資料段落是一個 link critical section；IdP HTTP I/O 一律在其之前，段落內重新讀取並驗證 provider（enabled、incarnation、generation、issuer、client、AllowedGroups）與 link。角色同步順序為「同步 origin → `UpdateLinkSyncedRoles`（link fence，交易內以鎖定的 current read 判斷存在）」；link 不存在時撤回剛授予的角色、標記 UOW rollback-only、回傳 `ErrLinkNotFound`，不發 token。Unbind 為「撤權 → 刪 link → 再撤權」。兩者在交易內的鎖順序都是 origin → link。
  - `Config.LinkTx` 讓應用把段落放進 Store 與 RoleStore 共用的資料庫交易（典型為帶 tenant scope 的 `uow.Within`）；ctx 已有有效 UOW 時直接加入。這是 SQL store 的建議正式配置。
  - 沒有交易時採補償協定：所有交錯都不殘留授權，但「授權寫入後、補償完成前程序崩潰」仍可能留下無 link 的 origin 授權。這是跨資源無原子提交的 DESIGN_LIMITATION，不宣稱已消除。
- **晚到寫入 tombstone（M-04）**：GC 回收過期的 `uploading` 列時改為 `deleting` 並保留 late-write fence（`upload_lease_until = 回收時間 + UploadLease`）：先刪實體 key，fence 過後的下一輪再刪一次才移除紀錄。Stage 無法確認租約（續約衝突，或續約失敗且已過最後確認期限）時取消 `Provider.Put`；Put 失敗或被取消代表遠端結果未知，以 `AbandonUpload` 轉成帶 fence 的 tombstone 並立即釋放配額。Provider 契約：取消或失敗的 Put 必須在 `UploadLease/2` 內停止寫入。限制：停頓超過 fence 後又恢復、寫入後隨即崩潰的上傳者仍可能遺留物件；`Provider` 介面沒有列舉能力，需以儲存端 lifecycle 規則或 namespace 對帳補足。S3 Provider 使用單次 `PutObject`，沒有未完成 multipart 殘留。
- **硬租約（M-05）**：選擇「過期即失效」。`CompleteUpload(ctx, id, token, now, stagedExpiresAt)` 只在 `upload_lease_until > now` 時升級，與 `ClaimExpiredOrphan`（`<= now`）互補且互斥；所有 adapter 使用同一注入時鐘的同一時間點。
- **Fixture 權限（M-07）**：`ucharness.Env` 新增 `AppDB`（PostgreSQL 為 app role pool 的 `*sql.DB`；SQLite／MySQL fixture 無角色分離，與 `DB` 相同）。`AdminDB` 只做 bootstrap／migrate／seed。每個受測 store 依 migration 的 GRANT／RLS 與生成應用的接線分派角色：業務 store 用 `AppDB`；events outbox／inbox、jobs／cron、tenant／scope authority 與 organization `AuthorityDB` 用 `WorkerDB`（生成應用的 `PANGOLIN_AUTHORITY_DSN` 即 `pangolin_worker`）；webhook 派送、audit 驗鏈／歸檔等跨 tenant 或跨 scope 的維運操作用 worker 角色的實例。租戶業務操作在測試中改走 transport 的正式路徑（Query 為唯讀 UOW、Command 為讀寫 UOW；`ucharness.InQuery`／`InCommand`／`Exec`），不再在 UOW 外靠特權連線繞過 RLS。
- **以真實角色揭露的產品修補（M-07）**：
  - `security/policy/database` 的授權讀取（`PrincipalRoleIDs`、`SnapshotRules`）在 UOW 外時，PostgreSQL 上以可信 binding 開短唯讀交易並設定 RLS 參數。transport 的 entry policy 在 `Within` 之前授權；原本在 app 角色下讀不到任何 grant，DB 授權一律拒絕。沒有 binding 時仍看不到 tenant 資料（fail closed），且 RLS 依 binding 而非呼叫參數。
  - `modules/objectversioning/blob` 的 `BeforeOverwrite` 要求可寫 UOW：版本快照與 blob 替換必須同交易提交。原本 standalone `Overwrite` 會先寫快照、再另開交易替換，替換失敗時留下孤兒版本；在 PostgreSQL app 角色下則直接違反 RLS。改為 UOW 外 `Stage`、UOW 內 `OverwriteFromStaged`。
  - 契約明文化：audit 鏈操作屬 worker 角色（應用角色 `exact_owner` 只見單一 scope，會誤報 `AUDIT_CHAIN_TAMPERED`）；webhook 派送屬 worker 角色；sharelink 兌換在 PostgreSQL 經 `SECURITY DEFINER` 函式，應用角色即可執行（已以真實角色驗證）。

## 公開 API 與資料變更

- `platform/blob`：`MetadataStore.CompleteUpload` 新增 `now`；`ClaimExpiredOrphan` 新增 `lateWriteFenceUntil`；新增 `AbandonUpload`；`ListOrphans` 不回傳 fence 未到期的 tombstone；`GCReport.Fenced`。自訂 store 必須實作新語意，否則無法編譯（刻意 fail closed）。無 schema 變更。
- `modules/identity/oidc`：`ProviderConfig.Revision`／`Incarnation`、`AuthState`／`LinkTicket.ProviderIncarnation`、`Config.LinkTx`；`Store.CompareAndSwapProvider` 的第三參數改為 expected revision。新 migration `4920008_oidc_provider_revision.sql`（三庫，純加法）：新增 `revision`（預設 1）與 `incarnation`，為既有列回填隨機值；MySQL 版本每一步可重試。v0.7.1 未包含此 migration。升級時尚未完成的登入 state 與 link ticket 因缺 incarnation 而失效，使用者重新登入即可。
- `security/policy/database`、`modules/objectversioning/blob`：行為修補如上，無公開簽章變更。`objectversioning/blob` 的 standalone `Overwrite` 改為回傳 `UOW_REQUIRED`。
- 驗證入口：`UC-BLB-11`、`UC-BLB-12`、`UC-OIDC-05`、`UC-OIDC-06`、以 app 角色執行的 `UC-POL-02`，以及 `scripts/regression_mutations.py` 新增的 9 個定向 mutant。
