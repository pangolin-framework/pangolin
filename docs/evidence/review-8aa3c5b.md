# 8aa3c5b 外部複查修補對照

審查基準：`8aa3c5b35c0e98578cbceeb08d3e4cc4b5ba6972`（`v0.8.0-dev`；本地接續 `0ba266610957079d70c0c114462ad16ba0d7aa80` ADR19 修補）。本文件描述修補與本機驗證入口，屬於開發中證據，不取代遠端 GitHub Actions 同候選 SHA 的檢查證據。決策與契約見 [ADR20](../adr/ADR20-review-8aa3c5b-fences.md)。

狀態用語：`FIXED`＝已修補並通過同來源本機三資料庫／競態／變異測試；`PARTIAL_PREREQUISITE`＝倉庫內工作流前置已備妥，遠端規則集仍待管理權限套用。

## 發現對照

| ID | 根因／結論 | 修補 | 驗證入口 | 狀態 |
|---|---|---|---|---|
| A-01 | `UpdateLinkSyncedRoles` 與 `DeleteLink` 僅以 `(tenant_id, provider_id, provider_generation, external_subject)` 比對；解綁後再綁定至另一帳號或同一帳號（cross-account／same-account ABA）時，過期回呼會命中新連結並核發舊帳號 Token 或污染角色，過期解綁亦會誤刪新連結 | 附加跨三庫遷移 `4920009_oidc_link_id.sql` 新增不可變 `link_id`（既有列回填 `legacy_*`）；`ExternalLink` 新增 `LinkID` 與實例專屬 `RoleOrigin()`；`oidc.Store` 新增 `VerifyLink` 並將 `UpdateLinkSyncedRoles`／`DeleteLink` 收緊為同時核對 `link_id`＋`account_id`（含 PG／MySQL 交易內 `FOR UPDATE` current read） | `UC-OIDC-07`（三庫 × 補償／交易兩模式：正向對照、跨帳號 ABA、同帳號回呼與解綁 ABA）；mutant `A01-key-only-link-fence` | FIXED |
| A-02 | `CollectOrphans` 於 `ListOrphans` 後、刪除紀錄前未重驗 `upload_lease_until`，無條件 `DeleteRecord(id)` 會抹除刪除實體檔期間被 `AbandonUpload` 延長圍欄的墓碑 | `blob.MetadataStore` 新增 `FinalizeOrphan(ctx, id, observedFence, now)`（PG／MySQL 微秒對齊重驗 `upload_lease_until` 未變動且已到期），圍欄已被延長時保留墓碑且不計入 `GCReport.Deleted`；`DeleteRecord` 收緊為僅允許 `state='deleting' AND upload_lease_until IS NULL` | `UC-BLB-11`（`negative-finalize-orphan-preserves-extended-fence` 三庫）；`platform/blob` 單元測試；mutant `A02-unverified-finalize-fence` | FIXED |
| A-03 | `MarkDeleting` 允許命中 `StateUploading` 並清空 `upload_token`／`upload_lease_until`，讓進行中上傳失去晚到寫入圍欄 | `MarkDeleting`（SQL 與 Memory）僅允許 `StateStaged`／`StateCommitted`（及對既有 `StateDeleting` 冪等保留原圍欄），對 `StateUploading` 回傳 `ErrStateConflict` 且不清除租約或釋放配額 | `UC-BLB-11`（`negative-mark-deleting-rejects-active-upload-lease` 三庫）；mutant `A03-mark-deleting-clears-upload-lease` | FIXED |
| A-04 | `modules/objectversioning/blob.PruneCleanup` 在未提交的 `ReadWrite` UOW 內直接執行 `Provider.Delete`，外層回滾或失敗會造成不可逆實體資料遺失，且未保護 `Restore` 共享同一 Blob 之保留版本 | `Registry` 新增 `OverwritePolicy()`；`PruneCleanup` 要求活躍 `ReadWrite` UOW，同交易檢查剩餘版本共享引用後僅呼叫 `c.MarkDeleting` 寫入 `StateDeleting` 墓碑（失敗一律 `uow.Fail` 回滾整筆修剪），實體 bytes 由提交後 Worker `CollectOrphans` 冪等回收 | `UC-VER-09`、`UC-VER-11`（三庫：外層回滾、hook 失敗、`CommitUnknown` 回滾／已提交、Worker 失敗重試與重啟、`Restore` 共享引用保護）；`bridge_test.go`；mutant `A04-precommit-physical-prune-delete` | FIXED |
| A-05 | `Config.RoleStore == nil` 時 `syncGroupRoles` 直接返回 `nil`，繞過連結存活圍欄，解綁後並發回呼仍可發證 | `syncGroupRoles` 於 `RoleStore == nil` 時強制呼叫 `Store.VerifyLink(ctx, link)`（失敗呼叫 `uow.Fail` 並回 `ErrLinkNotFound`） | `UC-OIDC-07`（`boundary-roleless-login-fenced-against-unbind-*` 三庫 × 兩模式）；mutant `A05-roleless-login-skips-fence` | FIXED |
| A-06 | `CompleteUpload` 回傳未知錯誤時，底層可能已轉為 `StateStaged` 甚至已被後續交易 `Commit`；舊版 `cleanupUpload` 無條件刪除實體 bytes 可能誤刪已提交物件或留下卡住配額的 `StateStaged` 孤兒 | `CompleteUpload` 於 `StateStaged` 期間保留 `upload_token`（`Commit`／`Replace` 清除）；`AbandonUpload` 允許持原 `upload_token` 回收未提交的 `StateUploading`／`StateStaged` 列並釋放配額；若 `AbandonUpload` 回傳非 `nil` 且非 `ErrNotFound`（如已 `Commit` 或 DB 離線），`cleanupUpload` 立即返回、不呼叫 `Provider.Delete` | `UC-BLB-11`（`boundary-complete-upload-unknown-outcome-verifies-ownership` 三庫四分支）；mutant `A06-unconditional-cleanup-delete` | FIXED |
| A-07 | 無 PR 工作流下，`.github/workflows/ci.yml` 與 `docs.yml` 原僅在 `main`／`develop` push 觸發，候選 merge SHA 在進 `develop` 前無法先在遠端取得 4 個必要 checks | 於 `.github/workflows/ci.yml` 與 `.github/workflows/docs.yml` 的 `on.push.branches` 新增 `'candidate/**'`，使 `candidate/<topic>` 可先取得同 SHA 完整 checks 再 fast-forward `develop` | workflow YAML 與靜態驗證；遠端 ruleset 尚未套用，`tests/quality/governance.json` 維持 `ACCEPTED` | PARTIAL_PREREQUISITE |

## 定向 mutation

`scripts/regression_mutations.py` 保留既有 21 個歷史 mutant，並新增 6 個對應本次缺陷的 mutant（`A01-key-only-link-fence`、`A05-roleless-login-skips-fence`、`A02-unverified-finalize-fence`、`A03-mark-deleting-clears-upload-lease`、`A06-unconditional-cleanup-delete`、`A04-precommit-physical-prune-delete`），登錄共 27 個。

## 本機執行結果

服務：本機隔離 `deploy/compose/ci.yaml`（PostgreSQL 18.7、MySQL 8.4、NATS JetStream 2.15.3、Redis 7.4、RustFS S3、test-idp），設定 `PANGOLIN_UC_REQUIRE_ALL_ENGINES=1`。

| 項目 | 指令／範圍 | 結果 |
|---|---|---|
| 契約、治理與靜態閘門 | `contracts.py check`、`release_manifest.py --check`、`template_bundle.py --check`、`regression_governance.py`（11 invariants／401 high-risk UCs）、`test_quality_gate.py --check-static`、`docs_examples.py`（12 組獨立範例專案編譯）、`tests/verification`（133 項 Python 測試）、`tools/archguard` | 全數通過 |
| OIDC 子模組（真三庫＋UC 證據＋覆蓋率） | `go -C modules/identity/oidc test -p=1 -count=1 -json .` + `scripts/usecase_evidence.py`（`release` profile） | 全數通過，0 fail、0 skip；release UC 證據 66／66 leaf 通過；語句覆蓋率 `90.1%`（`>= 90.00%`） |
| 根模組三庫整合與跨模組旅程 | `go test -p=1 -count=1`：`platform/blob/...`、`modules/objectversioning/...`、`tests/usecases/platform/blob/...`、`tests/usecases/modules/objectversioning/...`、`tests/usecases/security/policy/...`、`tests/usecases/persistence/migration/...`、`tests/usecases/journeys/...`，以及 `go test -p=1 -count=2 -tags=integration ./tests/portability`（同步修補 `8aa3c5b` 遠端 CI `06-integration.log` 撞上 `chk_oidc_provider_incarnation` 之 `oidc_providers`/`oidc_links` 欄位與 MySQL 清表清單）與 `-tags=integration ./tests/database ./tests/integration/flow ./tests/integration/uow` | 全數通過，0 fail、0 skip |
| 修改套件逐一未進位語句覆蓋率 | 真實三庫合併計算未進位整數語句覆蓋率（`cov * 100 >= tot * 90`） | `modules/objectversioning/blob`: `93.65% (59/63)`、`platform/blob`: `93.98% (531/565)`、`platform/blob/database`: `90.19% (423/469)`、`modules/identity/oidc`: `90.1%` |
| 其餘可選 Go 子模組與全倉單元測試 | `persistence/bob`（`94.9%`）、`platform/blob/s3`（`100.0%`）、`platform/cache/redis`（`98.3%`）及全倉 112 個根模組建置／`go vet`／單元測試（含 `internal/scaffold`） | 全數通過，0 fail |
| Linux `-race`（真三庫） | `golang:1.27.4-bookworm` 容器 `CGO_ENABLED=1 go test -race -p=1 -count=1`：`modules/identity/oidc`、`platform/blob/...`、`modules/objectversioning/...`、`tests/usecases/platform/blob/...`、`tests/usecases/modules/objectversioning/...` | 10 個套件全數通過，0 data race |
| 歷史版本升級與定向 mutation | `python scripts/history_regressions.py`（`v0.5.0` → candidate 4 段歷史）與 `python scripts/regression_mutations.py`（真實三庫） | `history_regressions.py` passed；27／27 個 mutant 原碼全過、變異體全數由指定回歸測試失敗攔下並通過 `validate` |

尚未完成：遠端 GitHub Actions 同候選 SHA 的 4 個必要 checks（未經指示不執行 `git push`），以及 A-07 遠端 GitHub ruleset 啟用。
