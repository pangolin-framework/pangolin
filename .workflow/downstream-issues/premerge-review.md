# 七項下游變更的合併前審查

2026-12-17，分支 `codex/uow-sqlite-assessment`，基底 `9624ea1`。以下是未提交工作樹的驗證結果。第 02 項維持結案。

## 發現與修正

| 優先度 | 項目 | 重現與影響 | 修正及回歸 |
|---|---|---|---|
| 高 | 03 | API key 驗證器回傳 session、代理身分或遺失委派資訊，可能讓後續授權走一般主體路徑。 | [身分管線](../../security/identity/pipeline.go) 檢查 method、Actor、保留的金鑰識別碼與 assurance。保留自訂 service 名稱。原本對所有 service 強制加前綴的修正誤拒 `ci-bot`，由既有 UC-IDN-01 抓出，已修正並加入[正反例](../../security/identity/delegation_test.go)。 |
| 高 | 04 | 新帳號可能取得同 ID 的舊 API key 或裝置。角色 ID 也可能仍有授權，或在角色提交和帳號指派之間新增權限。 | [匯入器](../../modules/accountimport/account.go) 在寫入前查核該 tenant scope 的既有憑證與授權，於帳號交易內重讀角色。三庫均以[真實 store](../../tests/portability/account_import_test.go) 驗證殘留憑證、角色授權與零寫入。另注入讀取失敗及角色異動。 |
| 高 | 04 | 預檢及正式匯入均曾接受單一位元組摘要、全零或單位點公鑰。無效 UTF-8 與 NUL 也可能使三庫行為不一致。 | [回歸案例](../../modules/accountimport/review_test.go) 驗證匯入的 PHC 下限、標準編碼的 Ed25519 曲線點與小階點排除，以及文字合法性。既有密碼登入規則未變。`filippo.io/edwards25519` 沿用 v1.2.0，改列直接依賴。 |
| 高 | 07 | SQLite 從 A 進入 B 再回 A，原先只看最近一層的寫入許可。兩種父交易狀態各等到 2 秒逾時。 | [祖先交易測試](../../tests/database/sqlite_pressure_test.go) 驗證已寫入時 100 ms 內拒絕，未寫入且有空閒連線時能獨立提交。五輪各 1,600 次同資源衝突共 8,000 次，最慢 347.079 µs。 |
| 中 | 01 | 欄位別名 `"into"` 被誤分類成寫入。引號未結束仍會被當作讀取。 | [Ent 測試](../../persistence/ent/driver_test.go) 在三庫執行唯讀投影。完整引用的內容不參與鎖定關鍵字判定，語意不明時保守要求可寫。僅適用可信任的 Ent SQL。 |
| 中 | 06、08 | 已被上游取消的工作仍會派送關閉通知。Host 可重複登記同一參與者，HTTP 參與者還可直接登記自己，導致遞迴。 | [工作生命週期](../../kernel/runtime/participant_test.go) 檢查取消狀態並拒絕 Host 重複登記。[HTTP 清單](../../transport/http/admission_race_test.go) 排除自己、內部 WorkGroup 及可比對的重複參與者。應用仍需避免自行組出循環依賴，通知須能處理同時斷線。 |
| 通過 | 05 | 重新檢查接入與 Quiesce 的交界，未發現新的狀態碼缺陷。 | 每輪 512 個請求與 16 次 Quiesce 競爭，五輪通過。拒絕回 503 Problem Details 及 Retry-After。另測 HAProxy、PROXY protocol 與 WebSocket 1001。 |

## 驗證範圍

- Windows 使用 Go 1.27.4，`go test -count=1 -p 5 ./...`、`go vet ./...`、整合標籤的相關套件 vet、Ent 子模組測試、契約、範本、release manifest、靜態品質檢查與 134 項 Python 驗證通過。根模組 176 個有測試的套件。
- Linux amd64，CGO 開啟，Go 1.27.4。使用[前次驗證的隔離服務與測試入口](race-evidence.md)，PostgreSQL 18.7、MySQL 8.4、SQLite。`go test -race -count=1 -p 3 -timeout=6m -cover ./kernel/... ./security/... ./persistence/... ./modules/... ./platform/audit/... ./transport/... ./tests/portability ./tests/usecases/security/identity` 涵蓋 69 個有測試的套件。另執行真三庫整合、Ent driver 與產生的 client、Bob、OIDC、資料庫故障注入和 HAProxy。下列兩個指令聚焦本次修正。

```sh
go test -race -count=5 -tags=integration -timeout=3m -run 'TestReview|TestConcurrentRegistrationAndStop|TestConcurrentQuiesceAdmission|TestWebsocketSlow|TestDelegatedConcurrent|TestSQLiteWriterPressure' ./kernel/runtime ./transport/http ./security/identity ./modules/apikey ./modules/accountimport ./tests/database
go -C persistence/ent test -race -tags=integration -count=1 -cover -timeout=3m .
```

最後一輪每庫 1,000 個帳號的預檢與正式匯入分別耗時 PostgreSQL 2.22／3.97 秒、MySQL 4.21／10.03 秒、SQLite 4.77／14.40 秒。這是同一測試環境下開啟 race 偵測的單次結果，無法用於估算正式環境吞吐量。

本機原始紀錄在 `artifacts/uow-probe/review/`。`before.log`、`second-before.log` 是修正前的失敗案例，`rounds.log` 為五輪壓測。身分管線調整後重跑的結果在 `rerun1.log`、`rerun2.log`、`rerun3.log`。`sources.sha256` 記錄本輪檢查的 19 個原始碼與測試相關檔案。Windows 前後兩次根模組測試分別在 `artifacts/uow-probe/root-review.log`、`artifacts/uow-probe/root-final-review.log`。未執行完整遠端發版 Gate。

## 範圍外的既有風險

三庫都重現[登入寫入中斷](../../tests/portability/login_rollback_test.go)。在建立 session 後故意讓 refresh token 寫入失敗，UOW 內查回 0 筆，獨立呼叫則留下 1 筆尚未撤銷的 session。測試會撤銷該筆 session。此結果只證實資料留存，未證實用戶端取得可用憑證。本次未改動這條登入流程。
