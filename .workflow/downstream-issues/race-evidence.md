# 七項下游需求的 Linux 驗證紀錄

於 2026-12-17 在 `codex/uow-sqlite-assessment` 工作樹執行。基底為 `9624ea1`，含未提交變更。測試容器使用 Go 1.27.4、Linux amd64、CGO、Debian 12，資料庫為專用 PostgreSQL 18.7、MySQL 8.4 與 SQLite。第 02 項已結案，三庫 UsernameCase 同步回歸通過。

## 修復前後

- **01 Ent 鎖定查詢**。原本以固定空白比對 SQL，五個負向案例被當作一般 SELECT，包含 `FOR NO KEY UPDATE`、`FOR KEY SHARE`、`LOCK IN SHARE MODE` 以及換行、Tab。改用關鍵字邊界和空白判定，三庫均在唯讀 UOW 回傳 `ErrReadOnly`。驅動僅支援可信任的 SQL，無法取代資料庫隔離。[案例](../../persistence/ent/stress_test.go)
- **04 雙程序匯入**。父子程序讀取同一個尚不存在的名稱，在 CreateAccount 前以 pipe 同步。修復前 SQLite 第二個 writer 收到 SQLITE_BUSY，整批中止。現在 SQL 層保留原始錯誤並標記 `ErrWriteContention`。只有離線匯入列確認 RolledBack 後會重開交易，最多四次，重查權限與衝突。遇到 Unknown、取消或重試用盡會停止。修復後 SQLite 單獨三輪及最終三庫均驗證一方成功、另一方回報衝突，兩方各自的下一筆均成功。[案例](../../tests/portability/import_stress_test.go)

## 實測範圍

| 項目 | 負載與故障 | 觀察結果 |
|---|---|---|
| 01 | 每庫 64 個 goroutine 共用 Ent driver，交易獨立，另在同一根交易保留未關閉 cursor。強制 PostgreSQL 與 MySQL 終止測試連線，SQLite 取消操作。 | 每庫留下預期的 32 筆，平行 SQL 拒絕，吞掉 Scan 錯誤仍回滾，連線故障後可重新提交。另以產生的 Item client 在三庫驗證 Tx、Save、Get 與混合交易。 |
| 03 | [兩個 API key service](../../modules/apikey/delegation_pressure_test.go) 共用 SQLite，12 個併發讀者跨越停權、顯式 deny、撤銷 key 三種變更，另注入會員權威故障。 | 兩輪通過。授權上限始終有效。變更提交後開始的檢查拒絕失效授權，停權已查回實際帳號狀態。測試不要求撤銷已完成的操作。 |
| 04 | 每庫 1,000 個帳號逐列預檢與匯入，另於 PostgreSQL 已完成提交時從 pgx 的回覆串流截斷 CommandComplete。 | 預檢零寫入，正式各 1,000 筆。提交結果未知時只回報一列，保留 OperationID。獨立連線查回已提交帳號，下一列未執行。 |
| 05 | [512 個並行 HTTP handler 呼叫與 16 次 Quiesce](../../transport/http/admission_race_test.go) 同時起跑，另測真實升級請求。 | 三輪通過，實際執行數與成功回應數相符，拒絕時回 503 Problem Details 與 Retry-After。 |
| 06 | [HAProxy 3.2](../../transport/http/haproxy_shutdown_test.go) 兩個 TCP frontend 實際送出 PROXY v1/v2。另測截斷標頭，以及 8 正常、48 不讀取、8 已斷線的 WebSocket 與 8 次並行 Cancel。 | 三輪皆收到預期 503 或 1001 與原因。混合負載的 Cancel 約 250.6 至 251.7 ms，所有 handler 釋放。截斷標頭以 net.Pipe 注入。 |
| 07 | [16 個 writer，每輪各 100 筆，30 輪](../../tests/database/sqlite_pressure_test.go)。另測等待期間取消、另一資源、RETURNING、Memory、Wrap、池上限 1 與 2。 | 約 181 秒內 48,000 次衝突均為 NotStarted，最大拒絕時間 1.054433 ms。每輪獨立核對筆數、ID 總和、使用中連線與 writer permit 再利用。 |
| 08 | [64 個參與者各嘗試登記 3 次，同時 64 個 Stop](../../kernel/runtime/registration_race_test.go)。其中 1 個已由建構函式登記。 | 三輪通過，每個參與者只排空一次，所有 Quiesce 先於 Drain。另回歸真實 TCP listener 的正常停機、啟動失敗與 panic。 |

### 1,000 筆匯入耗時

| 引擎 | 預檢 | 正式匯入 |
|---|---:|---:|
| PostgreSQL | 1.976 秒 | 3.292 秒 |
| MySQL | 3.430 秒 | 9.838 秒 |
| SQLite | 3.145 秒 | 17.193 秒 |

此為啟用 race detector 且共用主機負載下的單輪觀察，未用於推估正式環境吞吐量。資料集共用已產生的 PHC，憑證、角色與簽章另由 AccountImport 案例驗證。

## 重現

在獨立 Linux 測試環境從 repo 根目錄執行。資料庫使用 `deploy/compose/ci.yaml` 及 `scripts/local_ci.py` 的容器內 DSN 設定。僅可指向一次性資料庫，整合測試會建刪資料庫、重建資料表及終止自己的資料庫連線。HAProxy 要與測試程序共用 loopback，配置使用 [shutdown-haproxy.cfg](../../transport/http/testdata/shutdown-haproxy.cfg)，映像為 `haproxy:3.2-alpine@sha256:b3e936bc948e6f0ad5adc6e9871ec3a2b4b5693786340bb2dc41b4d106e98721`。

```sh
go test -race -count=1 -p 3 -timeout=6m -cover ./kernel/... ./security/... ./persistence/... ./modules/... ./platform/audit/... ./transport/... ./tests/portability
go -C persistence/ent test -race -tags=integration -v -count=1 -cover -timeout=3m .
go -C persistence/bob test -race -count=1 .
go -C modules/identity/oidc test -race -count=1 .
go test -race -count=1 -timeout=6m -tags=integration -v ./tests/portability -run '^TestRealThreeDatabasesFullPlatformPortability$'
go test -race -count=1 -timeout=3m -tags=integration ./tests/database
go test -race -count=30 -tags=integration -timeout=6m -run '^TestSQLiteWriterPressure$' -v ./tests/database
go test -race -count=2 -tags=integration -run 'TestDelegatedConcurrent|TestSQLiteWriterPressure' ./tests/database ./modules/apikey
go test -race -count=3 -run 'TestConcurrentRegistrationAndStop|TestConcurrentQuiesceAdmission|TestWebsocketSlow' ./kernel/runtime ./transport/http
go test -race -count=3 -tags=haproxy -timeout=60s -run '^TestHAProxy' ./transport/http
```

Linux 主回歸涵蓋 68 個有測試的套件，另跑上列子模組、整合與壓力案例。Windows 執行相關 Go 測試、go vet、契約、範本、版本清單、靜態品質與 134 項 Python 驗證。此為工作樹局部驗收，未執行完整遠端發版 Gate。Linux 原始紀錄保留在本機 `artifacts/uow-probe/race-linux/`，`sources.sha256` 對應本輪測試與修正的檔案。`import-pre.log` 與 `ent-adversarial.log` 是修復前失敗紀錄。產生的 Ent client 在 `artifacts/uow-probe/entclient/`，屬本機驗證樣本。
