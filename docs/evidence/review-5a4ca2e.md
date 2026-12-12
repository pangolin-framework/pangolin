# 5a4ca2e 外部複查修補對照

審查基準：`5a4ca2ed3563536291fd4c7db1b4944f3445e04e`（`v0.8.0-dev`）。本文件描述修補與驗證入口，是開發中證據，不是已發布版本或遠端 gate 的 Verified 證據。決策與契約見 [ADR18](../adr/ADR18-review-5a4ca2e-fences.md)。

狀態用語：`FIXED`＝已修補並有同來源本機測試；`DESIGN_LIMITATION`＝契約明示、不宣稱消除；`BLOCKED`＝需要本機無法取得的權限或環境。

## 發現對照

| ID | 根因／結論 | 修補 | 驗證入口 | 狀態 |
|---|---|---|---|---|
| M-01 | 已本機重現：以 `pool_max_conns=4` 跑 `TestUC_UOW_04`，得到與 CI 相同的 `UOW_ROLLED_BACK`、5.00s。pgxpool 預設 `MaxConns = max(4, NumCPU)`，4 vCPU runner 只有 4 條連線，第 4 個巢狀 RequiresNew 等不到第 5 條連線而先撞 timeout。產品 depth 判斷在 Begin 之前（`persistence/uow/manager.go`），無缺陷 | fixture role pool 固定 `MaxConns = 12`；depth 案例先驗容量，再斷言 admitted 子層數、拒絕當下恰持有「根＋4」條連線、結束後 0 條；UC-UOW-20 另斷言 timeout cause 為 `context.DeadlineExceeded`、callback 未執行、無殘餘連線 | `TestUC_UOW_04`、`TestUC_UOW_20`；把容量改回 4 時，測試立即以容量訊息失敗而非 5s timeout | FIXED |
| M-02 | 同世代設定以 generation 做 CAS，等於沒有 CAS | `ProviderConfig.Revision` 全設定樂觀 token；更新必須回傳 `Revision`＋`Incarnation`；store 以 `revision`＋`incarnation` 條件更新 | `UC-OIDC-05`（兩個獨立 store／service、stale 快照、reload 後成功、相同值更新在 MySQL 不誤判） | FIXED |
| M-03 | 已讀 link 的 callback 可在 unbind 之後重新授權 | link critical section＋`Config.LinkTx`；角色同步後過 link fence（交易內鎖定 current read）；unbind 為撤權→刪 link→再撤權；IdP I/O 在交易外、段落內重驗 provider | `UC-OIDC-06`：三庫 × 補償／交易兩模式 × 三種交錯（unbind 先於授權、unbind 於授權後、callback 落在 unbind 撤權與刪 link 之間），MySQL 交易模式使用 RepeatableRead | FIXED；非交易模式的程序崩潰窗口為 DESIGN_LIMITATION |
| M-04 | GC 刪除 metadata 後晚到的 Put 無紀錄可追 | 回收 uploading 列保留 late-write fence tombstone、fence 後再刪一次；Stage 失去租約即取消 Put；失敗／取消的 Put 以 `AbandonUpload` 留下 fenced tombstone | `UC-BLB-11`（三庫：崩潰上傳者在 GC 後寫入、無清理、fence 後回收；租約遺失取消 Put）；`platform/blob` 單元測試 | FIXED；停頓超過 fence 後恢復又崩潰的寫入者為 DESIGN_LIMITATION |
| M-05 | `CompleteUpload` 未檢查租約 | 採硬租約：`CompleteUpload(..., now, ...)` 要求 `lease > now`，與 claim 互補 | `UC-BLB-11` boundary（前一 tick、精確到期、過期未 GC、GC 已 claim），不使用 Sleep | FIXED |
| M-06 | 刪除重建可重用信任身分 | 不重用的 `Incarnation` 綁定 state／ticket／CAS | `UC-OIDC-05` boundary（同 ID／issuer／client／generation／revision 重建，舊 state、ticket、管理快照皆拒絕，新流程成功） | FIXED |
| M-07 | 受測 store 以 admin（PostgreSQL 超級使用者）連線建構，RLS／GRANT 從未以真實角色驗證 | `Env.AppDB`；依 migration GRANT／RLS 與生成應用接線，把 103 個建構點分派給 `AppDB`／`WorkerDB`，seeding 留在特權連線；租戶業務操作改走 Query／Command UOW（`ucharness.InQuery`／`InCommand`／`Exec`）。改用真實角色後 PostgreSQL 出現 82 個失敗，逐一判定：多數是測試在 UOW 外呼叫（正式路徑為 UOW），另揭露兩個產品缺陷並修補：`security/policy/database` 在 UOW 外的授權讀取（entry policy 時機）讀不到任何 grant，一律拒絕；`objectversioning/blob` 的 standalone `Overwrite` 先寫版本快照再另開交易替換，非原子、在 app 角色下違反 RLS。另把 audit 驗鏈／歸檔（worker 角色）、webhook 派送（worker 角色）的角色契約寫入 README | `UC-BLB-12`；以 app 角色執行的 `UC-POL-02`（含 PostgreSQL 依 binding 而非參數的 RLS 斷言、無 binding fail closed）；bridge 單元測試（standalone `Overwrite` 回傳 `UOW_REQUIRED`、無殘留）；root UC 全套件以正確角色 2,860／2,860 通過 | FIXED |
| M-08 | 唯讀查詢（2026-12-12）：`develop` rulesets 為 `[]`、branch protection 回 404，目前沒有任何強制 | `deploy/develop-ruleset.json` 移除「經 PR 合併」規則（本專案不使用 PR），保留禁止刪除／force push 與 4 個必要 checks。注意：沒有 PR 時，必要 checks 必須先在同一 SHA 上跑過，才能推進 `develop`；目前 `ci.yml`／`docs.yml` 只在 `main`／`develop` push 與 PR 觸發，套用前須讓候選分支的 push 也觸發這些 checks。遠端套用需維護者授權 | — | BLOCKED（需遠端授權與決策）；`governance.json` 不升級為 ENFORCED |

## 定向 mutation

`scripts/regression_mutations.py` 新增 9 個 mutant（`M02-stale-provider-snapshot`、`M06-reused-provider-incarnation`、`M03-unfenced-role-sync`、`M03-snapshot-link-fence`、`M04-unfenced-gc-reclaim`、`M04-put-outlives-lease`、`M05-soft-upload-lease`、`M07-unscoped-entry-authorization-read`、`M07-standalone-version-archive`），並更新 `N03`、`N06` 的錨點以對應新實作；登錄共 20 個。

## 本機驗證紀錄

本機原始 log 存於 `artifacts/review-5a4ca2e/`（不入版控）。本機結果不取代遠端 GitHub Actions 的同候選 SHA 證據。

- 靜態：`go build ./...`、`go vet`（root 全部套件與 `modules/identity/oidc`）、`gofmt`、`python scripts/contracts.py check`、`python scripts/release_manifest.py --check`、`python scripts/template_bundle.py --check`、`python scripts/regression_governance.py`、`python -m unittest discover -s tests/verification`（133 項）皆通過。
- 其餘執行結果見下方「執行結果」。

## 執行結果

服務：本機 `deploy/compose/ci.yaml` 的 PostgreSQL 18.7、MySQL 8.4、NATS；`PANGOLIN_UC_REQUIRE_ALL_ENGINES=1`。

| 項目 | 指令／範圍 | 結果 |
|---|---|---|
| M-01 重現 | `pool_max_conns=4` 跑 `TestUC_UOW_04`（修補前 fixture） | 失敗，與 CI 相同：`UOW_ROLLED_BACK`、5.00s |
| M-01 修補 | 同上設定改用修補後 fixture；容量改回 4 的反向檢查 | 通過；容量不足時立即以容量訊息失敗 |
| 報告指定指令 | Linux 容器 `--cpuset-cpus 0-3`（`nproc=4`，同 CI runner）`go test -race -count=20 -run '^TestUC_UOW_(04\|20)_'` | 通過，無 data race |
| M-07 揭露 | 受測 store 改用真實角色、尚未調整測試路徑時的 root UC | PostgreSQL 82 個失敗（SQLite／MySQL 全過），逐一判定如 M-07 列 |
| Root UC 全套件 | `go test -p=1 -count=1 -json ./tests/usecases/...`（M-07 完成後，`PANGOLIN_REALTIME_NATS_URL` 已設） | 2,860 run／2,860 pass／0 fail／0 skip；`scripts/usecase_evidence.py` 以 release profile 核對 2,033／2,033 個必要 leaf |
| OIDC 子模組 | `go -C modules/identity/oidc test -p=1 -count=1 -json .` | 78 pass、0 fail、0 skip；UC 證據核對 45／45 leaf（release profile） |
| `-race` | Linux 容器 `nproc=4`：`platform/blob/...`、`security/policy/...`、`modules/objectversioning/...`、OIDC 模組，以及本次改動的 UC 套件（blob、policy、objecttags、objectversioning、sharelink、webhook、processmanager、apikey、audit、journeys、uow） | 全數通過，無 data race |
| Root 單元測試 | `go test -count=1` root 全部非 UC 套件 | 111 個套件 ok，0 fail |
| 定向 mutation | `python scripts/regression_mutations.py` | 20／20：原碼通過、mutant 由指定測試失敗攔下；`validate` 判定 passed（工作樹未提交，報告標記 `working_tree_dirty`） |

尚未完成：遠端 GitHub Actions 同候選 SHA 的四個必要 checks（需要 push）、M-08 遠端強制。
