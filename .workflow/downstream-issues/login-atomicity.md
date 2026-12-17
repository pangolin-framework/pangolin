# 登入憑證原子性回歸

2026-12-17，`codex/uow-sqlite-assessment`，以 `affe591` 加本機未提交修改驗證，Go 1.27.4。這份結果更新了[合併前審查](premerge-review.md)最後一節。

## 修復前後

原本在 UOW 外先提交 session，再建立 refresh token，第二次寫入失敗時已有一筆 session 留在資料庫。現在密碼登入與外部登入都先產生憑證與簽章，再呼叫 `Store.CreateSessionWithRefreshToken`。SQL Store 在 UOW 內使用同一個 Executor，獨立呼叫使用單一短交易。記憶體 Store 在同一把鎖內檢查衝突、更新兩筆資料與反向索引。

[三庫案例](../../tests/portability/login_rollback_test.go) 在無其他登入的隔離資料庫上，暫時對 refresh 表加入租戶與帳號組合唯一索引。12 個登入同時起跑，session 各自使用隨機 ID，僅第二筆 INSERT 會遇到唯一鍵衝突。測試結束前移除這個索引，沒有產品 schema 變更。

| 資料庫 | 修復前單輪 session／refresh | 修復後每輪 session／refresh | 修復後三輪成功／失敗 |
|---|---|---|---|
| PostgreSQL 18.7 | 12／1 | 1／1 | 3／33 |
| MySQL 8.4 | 12／1 | 1／1 | 3／33 |
| SQLite WAL | 12／1 | 1／1 | 3／33 |

修復前用單一 Store 重現。修復後的三輪壓測加強為兩個 Store 共用資料庫。每輪查核全部 session（含已撤銷）、refresh 以及 `login.succeeded` 事件。另驗證密碼與外部登入失敗不回傳憑證、簽章故障、唯讀拒絕、吞掉錯誤後無法提交、外層回滾與提交、解除故障後恢復登入，以及原有成功登入仍可輪替 refresh token。

[SQLite 測試](../../modules/identity/database/login_atomic_test.go) 使用單連線及 `RAISE(IGNORE)` 分別讓任一新增回報零列，確認即使沒有 driver 錯誤也不會單邊寫入。[記憶體測試](../../modules/identity/login_atomic_test.go) 以 32 個 goroutine 競爭相同雜湊並查核索引，另測跨帳號、跨租戶、錯誤 revision 與取消。

## 重現與適用範圍

僅在隔離的測試資料庫執行。沿用[前次驗證環境](race-evidence.md)，Linux amd64，CGO 開啟。原始紀錄在 `artifacts/uow-probe/login/`。`red.log` 是修復前的失敗，`pressure.log` 是三輪結果，`three-engines.log` 是完整三庫平台回歸，`sources.sha256` 對應實測的 Go 檔案。

```sh
go test -race -p 1 -count=3 -timeout=6m -tags=integration -v ./tests/portability -run "^TestRealThreeDatabasesFullPlatformPortability$/^(postgres|mysql|sqlite)$/^LoginAtomicity$"
go test -race -count=5 -timeout=4m -run "TestMemoryLoginAtomicity|TestLoginIgnoredInsertRollsBack" -v ./modules/identity ./modules/identity/database
go test -race -p 1 -count=1 -timeout=6m -tags=integration -v ./tests/portability -run "^TestRealThreeDatabasesFullPlatformPortability$"
go test -race -count=1 -p 3 -timeout=6m -cover ./kernel/... ./security/... ./persistence/... ./modules/... ./platform/audit/... ./transport/... ./tests/portability ./tests/usecases/security/identity
go -C modules/identity/oidc test -race -count=1 -timeout=5m ./...
```

Linux `-race` 另通過 69 個套件和獨立 OIDC 模組。`modules/identity` 與 `modules/identity/database` 的單次套件覆蓋率分別為 92.6% 和 92.7%。Windows `go test -count=1 -p 5 ./...` 通過 176 個有測試的套件。`go vet ./...`、整合標籤 vet、契約、範本、版本清單、靜態品質與 134 項 Python 驗證通過，文件匯入檢查亦成功編譯 81 個獨立範例。

自訂 Store 須支援原子寫入，原先只攔截個別寫入的裝飾器也要轉接新方法。這次不清除既有殘留 session，不改動 MFA 消耗與事件投遞的交易範圍。交易提交回覆遺失仍可能需要對帳。這份證據限於本機，未執行遠端發版 Gate。
