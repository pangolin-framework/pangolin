# Nested 與 Value Object 開發版驗收

基線為 0.9.0-dev，分支 codex/nested-vo-plan，基底 1cad79bd0de09f10e4bf6a57904abd549f05d2b3 加本次未提交的工作樹。以下記錄本機整合結果。正式版本仍需同一提交的累積 Gate。

## 真實交易與配送

依 [Nested 測試說明](../../tests/integration/nested/README.md) 建立離線環境，在 Linux amd64、Go 1.27.4、JetStream 2.15.3 下執行 `go test -race -count=1 -v -timeout=300s ./tests/integration/nested`。三庫均開啟 NESTED_JS。只計算最底層案例，父測試及引擎群組不計入。

| 引擎 | 通過 | 特有情境 |
|---|---:|---|
| PostgreSQL 18.7 | 103 | COMMIT 送出前及收到回覆後斷線 |
| MySQL 8.4.13 | 104 | 兩種斷線、InnoDB 及限權帳號拒絕 DDL |
| SQLite 3.54.1 | 101 | 檔案資料庫與單一 writer |

合計 308 項，無跳過。原始輸出保留在工作區 `artifacts/nested-accept/d17-matrix3.log`，SHA-256 為 `f4f99d603d6970396bcd40c4abe226a0d582a858ea84175d61314c2318ab346b`。資料庫、JetStream 與 Go 容器均已移除。

- 在同一個根內先寫 1，撤銷 2，合併 3。獨立讀取業務資料及 Outbox 均只有 1、3。Local Event 順序一致。分支 2 僅通知失敗及處置，已合併孫層保留來源 ScopeID。
- 在儲存點內發生唯一鍵衝突可復原。強制根回滾、非法 SQL、錯誤 owner 和事件超限會阻止提交。HTTP 保留 operationId、transactionCode 和 outcome，獨立根的未知結果按操作識別去重。
- 動態路由切換後，原資料庫保留 1、2，新資料庫保留 4、5。Begin 到期後拒絕交付 callback，父仍可寫。SQL Adapter 取消監聽的登記與清理共用交易鎖。
- Broker 邊界逐庫計入兩個標頭。上限少一位元組及剛好等於上限均取得持久化確認，超過一位元組時業務與 Outbox 均為零筆。版本化 VO 從 Outbox 讀回後逐位元組比較，保留 Updated 和版本 7，排除私有欄位。
- 初次整合時容量測試覆蓋共用的追蹤 Publisher，已限制在個別測試內。Linux 競態檢查另發現逾時的回呼與下一個回呼可能重疊，已改為依序等待回呼結束，回呼仍須遵守取消。

- 新增控制點包裝器最初漏轉 DatabaseKey，Begin 提早失敗。已改為保留 database.Resource 完整介面，並同時要求根錯誤、是否進入 callback、實際資料與回呼均符合預期。三庫都已通過修正後案例。
- deep_cross 每庫先拒絕錯版事件，再撤銷一個分支並提交 V1、V2。每版核對完整 Payload、升版內容及私有欄位排除，兩筆 Outbox sent、各重複接收一次，最後兩筆 Inbox processed 及兩筆業務結果。這是指定路由的真實 JetStream 配送驗收。

## 決策與回歸入口

案例名稱以 [TestNested](../../tests/integration/nested/nested_test.go) 下的引擎子測試為準。其餘驗證標出套件。V 編號沿用原實作計畫。

| 決策 | 群組 | 可重現的檢查 |
|---|---|---|
| D01 | V01、V02 | nearest_required、nearest_command、nearest_grandchild、required_options_still_fatal。最近的邊界與選項衝突分別驗證 |
| D02 | V02、V05 | local_nil、nearest_explicit、root_escalation_through_two_children |
| D03 | V03、V04 | deep_admission_direct、required、nested 各測三種傳播均禁止進入 |
| D04 | V06、V07 | deep_unfinished 系列、deep_overlap_races、history_000 至 history_111。三位元分別控制三層成敗，獨立計算資料與通知次序 |
| D05 | V11 | domain、tools/vogen/fixture/shipment 的 TestNonComparable 檢查集合鍵、查找、相等性及重複拒絕 |
| D06 | V12、V13 | tools/vogen 的 TestGeneratedContracts 在外部模組重生及編譯。wire_roundtrip、deep_cross 對帳 |
| D07 | V05 | deep_late_force 驗證完成中 Busy、完成後 Closed |
| D08 | V04 | deep_opening_new、deep_inflight_new、cancel_during_begin |
| D09 | V08 | limits、deep_limits、deep_load、deep_depth_load |
| D10 | V12 | TestNonComparable 讓新版兩個 Dict 鍵降版後相等，EncodeV1 必須保留 Duplicate |
| D11 | V14 | deep_size、broker_-1、broker_0、broker_1 與 events/nats 的 TestPublisherBudget |
| D12 | V03、V05–V07、V13、V15、V16 | required_in_drain、lifecycle_handler_lifetime、settings、handler_generates_local_and_outbox |
| D13 | V03–V05、V15、V16 | independent_unknown、lifecycle_joined_unknown 對照 Go 與 HTTP，核對父子識別、去重和敏感資訊 |
| D14 | V01、V03–V06、V09 | force_during_savepoint、cancel_after_release、lifecycle_deadline_begin、parent_before_required、concurrent_required、pending_flush_is_scoped、public_reject_second |
| D15 | V02、V03、V05、V07 | scope_ids、lifecycle_ancestor_hooks、local_nil、child_rollback_then_root_unknown |
| D16 | V01、V04、V05、V09、V15 | ddl_control、lost_rollback、lost_release、route、joint_disconnect、各庫衝突。audit_idempotency 核對稽核、冪等、撤權拒絕重播及 PG FORCE RLS |
| D17 | V10–V13、V16 | TestReviewUnicode、TestReviewSet、TestGeneratedContracts、Bookstore 投影、ArchGuard、deep_cross |

## 其他本機檢查

記錄位於工作區 `artifacts/nested-accept/`。若要重現 Go 套件範圍，可取對應 log 中以 `ok` 開頭的每行第二欄作為套件參數。

| 驗收 | 觀察結果 | 記錄 |
|---|---|---|
| Linux Go 1.27.4 | `go test -race -count=1` 共 16 個套件，加上前述獨立三庫矩陣 | `d17-linux3.log`、`d17-matrix3.log` |
| Windows Go 1.27.5 | 39 個受影響套件 `go test -count=1` 及 `go vet` 通過。新增撤權斷言及基準後另跑 UOW 與整合測試、vet 和基準冒煙。基準使用空的控制指令，僅量測 Manager 成本 | `d17-go2.log`、`d17-vet2.log`、`d17-bench.log` |
| 外部使用者與範本 | `go test -count=1 ./internal/scaffold`，Ent、Bob 從子模組根目錄執行 `go test -count=1 ./...` | `d17-scaffold.log`、`d17-ent.log`、`d17-bob.log` |
| 契約、清單、Python | `python scripts/contracts.py check`、`python scripts/release_manifest.py --check`、`python -m unittest discover -v -s tests/verification -p test_*.py`。137 個工程檢查通過，104 個需求、602 個子情境與 3 份 Profile 的映射完整 | `d17-contracts.log`、`d17-manifest.log`、`d17-python.log` |
| [Nested 教學](../site/content/data/nested-uow.md)與 [VO 教學](../site/content/data/value-objects.md) | `python scripts/check_docs_imports.py` 驗證 2,804 處引用並編譯 87 個獨立範例。另在外部模組用教學的 Money 產生兩版、執行 `-check`、逐位元組核對 JSON 和失敗後原值 | `d17-docs-imports.log`、`d17-example.log` |
| Docusaurus 3.10.2、Node 22.23.4 | 在 `docs/site` 執行 `npm.cmd test` 通過 3 項，`npm.cmd run build` 以正常使用者快取建置繁中、英文及日文。靜態檢查 2,502 頁、210,135 條站內連結、36 份搜尋索引及 237 份 Markdown 鏡像 | `d17-docs.log`、`d17-site2.log` |

以上為開發版工作樹的功能驗收。未執行同一提交的完整 GitHub Actions、全倉覆蓋率、全部歷史升級、三種 Profile 的累積 E2E 或五項發布演練。清單映射完整不代表逐項執行，V16 的完整發行條件尚未驗收，未標記正式 Verified。
