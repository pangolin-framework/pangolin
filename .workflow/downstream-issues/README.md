# 下游採用 panGOlin 的八項 Issue 草稿

八份草稿按原提問順序編號。**第 02 項已在 develop 滿足原始驗收，已結案。** 其餘七項已在原 worktree 實作並完成下列本機驗證。原草稿和版本建議保留為修復前的查證紀錄，未建立遠端 Issue 或設定里程碑。

- `v0.8.5` 指 `a791ac4eade64fe113b326e804191872b71c2f4d`。草稿內連至 GitHub 的原始碼採此 tag，亦可在本機使用 `git show v0.8.5:路徑` 查閱。
- `develop` 指本機 `9624ea162c4419837796bf3866b6e696c5e94b73`（`0.9.0-dev`）。相對路徑指向此工作樹的開發版檔案。結論不包含更新的提交。
- 破壞性採保守判斷。若需修改現行明訂的身分保證，或更動現有呼叫可觀察的狀態碼、錯誤或執行時機，標「是」。新增可選能力且保留既有契約則標「否」。第 02 項的「否」指完成必要 schema 升級後的預設比對行為，仍須注意部署順序及 Go 未具名欄位的結構字面值。
- v0.9.0 建議涵蓋已完成的帳號政策、停機行為與 SQLite 衝突處理。Ent、委派身分與匯入涉及新依賴或跨模組契約，建議另列 v0.10.0。

<a id="verification"></a>

## 工作樹驗證結果

[登入憑證原子性回歸](login-atomicity.md) 記錄合併前審查所發現的 session 殘留問題及三庫修正結果。

[合併前審查與修正紀錄](premerge-review.md) 涵蓋七項變更、修復前後的回歸測試與尚存風險。

[七項壓力、故障注入與 Linux race 驗證](race-evidence.md) 記錄本輪實測、兩項修復與重現命令。

以 `9624ea1` 為基底，未提交，尚未跑完整發布 Gate。草稿原先的勾選狀態只描述基底。以下是修復後的測試入口與實際涵蓋範圍。

| 項目 | 驗證方式與結果 |
|---|---|
| 01 | [Ent](../../persistence/ent/README.md) 的 `go test -tags integration -count=1 .` 通過三庫。Ent、Current、Settings、Audit 共同提交或回滾，外部呼叫、唯讀寫入、重用交易均被拒絕。另以 Ent v0.14.6 臨時產生的 Item client 在三庫實測 Tx、Save、Get 與根交易回滾。 |
| 02、04 | [三庫案例](../../tests/portability/account_import_test.go) 由 `TestRealThreeDatabasesFullPlatformPortability` 執行。UsernameCase 與 AccountImport 在三庫通過。重複寫入同一金鑰引發真正的唯一鍵錯誤，單組回滾，後續帳號成功。另驗證原密碼、金鑰和裝置簽章。 |
| 03 | [TestDelegatedPrincipal](../../modules/apikey/delegation_test.go) 驗證權限交集、停權、撤權、撤銷金鑰及 SQLite 稽核落庫。SQL 稽核需套用 `audit.ChainMigrationsFor` 至 4900002 以支援 `extra_properties`。 |
| 05、06 | [TestWebsocketShutdown](../../transport/http/shutdown_test.go) 使用真實 WebSocket 握手，排空期間的新請求得到 503、Problem Details 與 Retry-After，已連線端收到 1001 和原因。通知由 handler 登記，網路斷線時無法保證送達。 |
| 07 | [SQLite](../../tests/database/sqlite_writer_test.go) 連線池上限 1、2 均小於 100 ms。另驗證 file、Wrap、Memory、RETURNING 和隔著唯讀根交易的祖先寫入。 |
| 08 | [Runtime](../../kernel/runtime/participant_test.go) 驗證 Start、StartRoot、排空逾時取消與真實 TCP listener 回收，涵蓋同一或後續 Start 失敗、panic 和正常 Stop。 |

## 修復前的查證範圍與重現

本次只執行現有測試，並保留前次 worktree 內的測試修改。勾選項代表測試已涵蓋，未勾選項為建議驗收條件。下游自製 Ent driver、完整匯入工具、實際 L4 與 WebSocket 客戶端沒有隨附，相關觀察已與原始碼查證分開。第 07 項父先寫的計時沿用先前 PoC，這次另跑內建的子先寫對照。

從 repo 根目錄執行以下兩組現有測試，共 18 個頂層測試通過。

```powershell
go test -count=1 -v -run '^(TestUsernameCase.*|TestAPIKeyCreatorBound.*|TestServerParticipantLifecycle|TestStartFailureDrainsPreviouslyStartedWorker|TestWorkGroup.*|TestConcurrentReadThenWriteAndNestedRequiresNewOnFileSQLite)$' ./modules/identity ./modules/identity/database ./modules/apikey ./transport/http ./kernel/runtime ./persistence/sqlite
go test -count=1 -v -run '^(TestAPIKeyTransparentDecoratorInvarianceAndIdentityBoundaries|TestPortholeQalumExactWireVectorsAndFullFlow|TestSQLiteRowAndCursorViews|TestSQLiteRequiredChildViews|TestRequiredTransactionLifecycle)$' ./modules/apikey ./modules/pubkeyauth ./persistence/database ./persistence/uow
```

第 02 項另以 [CI 隔離環境](../../deploy/compose/ci.yaml) 的 PostgreSQL 18.7、MySQL 8.4 與本機 SQLite 驗證。只在全新專用環境執行，測試會建庫與清表。依 [本機 CI 設定](../../scripts/local_ci.py#L585-L592) 設定測試用管理員、應用、Worker 及兩庫 DSN，清空 PANGOLIN_TEST_POSTGRES_DSN 與 PANGOLIN_TEST_PG_DSN 的外部覆寫。以下兩組的三庫子測均通過，無跳過。

```powershell
$env:PANGOLIN_UC_REQUIRE_ALL_ENGINES='1'
go test -p 1 -count=1 -v -tags=integration -run '^(TestRealThreeDatabasesFullPlatformPortability|TestUsernameCaseDeploymentRoles)$' ./tests/portability ./tests/usecases/modules/identity
```

第一次在沙箱內連接兩個 Docker 連接埠逾時，SQLite 通過。允許存取專用本機服務後重跑，UsernameCase 在 PostgreSQL、MySQL、SQLite 分別通過（1.66、0.77、0.23 秒），DeploymentRoles 亦逐庫通過。這些時間是單輪測試耗時，不代表登入效能。測試後已移除該 project 的容器、網路與資料卷。

## 總表

| 編號 | 標題 | 破壞性（是／否） | 預估影響的套件 | 建議版本 |
|---|---|---|---|---|
| 01 | [提供 Ent 的 UOW 轉接層與公開欄名介面](01-ent-uow.md) | 否 | `persistence/ent`、`persistence/database`、`persistence/postgres`、`persistence/bob` | v0.10.0 |
| 02 | [讓帳號名稱的註冊、查詢與唯一性支援區分大小寫](02-username-case.md) | 否 | `modules/identity`、`modules/identity/database`、`persistence/migration` | v0.9.0（開發版已實作） |
| 03 | [讓 creator_bound 金鑰可選擇以建立者為有效主體](03-api-key-principal.md) | 是 | `modules/apikey`、`security/identity`、`security/policy`、`platform/audit` | v0.10.0 |
| 04 | [提供可預檢、保留原 ID 與憑證的批次匯入服務](04-account-import.md) | 否 | `modules/identity`、`security/policy`、`modules/apikey`、`modules/pubkeyauth` | v0.10.0 |
| 05 | [停止接收請求後，HTTP 與 WebSocket 升級回覆 503](05-http-quiesce.md) | 是 | `transport/http`、`kernel/runtime` | v0.9.0 |
| 06 | [讓長連線在強制取消前有機會送出 WebSocket 1001](06-graceful-close.md) | 否 | `transport/http`、`kernel/runtime`、`modules/realtime/signalr` | v0.9.0 |
| 07 | [SQLite 父交易持有寫鎖時，讓 RequiresNew 寫入快速失敗](07-sqlite-requires-new.md) | 是 | `persistence/sqlite`、`persistence/database`、`persistence/uow` | v0.9.0 |
| 08 | [允許模組在 Start 登記 Host 停機參與者](08-module-participant.md) | 否 | `kernel/module`、`kernel/runtime`、`kernel/app` | v0.9.0 |
