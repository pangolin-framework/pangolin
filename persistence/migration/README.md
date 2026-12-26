# Goose 部署遷移

`New(sqlDB, dialect, fs, minimum, maximum, opts...)` 實作 PostgreSQL／MySQL／SQLite 部署 Runner；`NewPostgres(sqlDB, fs, minimum, maximum, opts...)` 是同一實作的 PostgreSQL 形式。`Apply` 驗證模組 DAG、缺漏／重複版本與版本順序，再以 Goose v3.30.0 執行。預設所有模組共用 `pangolin.goose_db_version`（MySQL／SQLite 為 `pangolin_goose_db_version`）及 `LockKey=0x70616e676f6c696e` 的 session advisory lock。JoinFS 可掛載各 package 的 embedded migration。

## 補跑與版本空間（Options）

- `WithAllowOutOfOrder(bool)`：預設 `true`。框架與產品共用版本空間時，框架新版常帶入比已套用產品 migration 更小的版本號；Runner 會先補跑缺漏版本、再套用新版本（Goose `WithAllowOutofOrder`）。傳入 `false` 恢復嚴格遞增，遇缺漏版本在任何 DDL 前拒絕。
- `WithTableNames(versionTable, checksumTable)`：讓產品使用獨立的版本表與 checksum 表。PostgreSQL 接受 `schema.table` 或 `table`；MySQL／SQLite 只接受單層名稱。每段需符合 `[A-Za-z_][A-Za-z0-9_]*` 且 ≤ 63 bytes，兩表不得同名；違反時回傳 `ErrInvalidOption`。
- `WithRequiredModules(modules)`：讓 `CheckCompatibility` 另外驗證這些模組的每一個 migration 都已套用且未被竄改。
- `WithLockKey(key)`：覆寫部署鎖鍵；同一資料庫的 Runner 應維持相同鍵讓 DDL 序列化。

## 鎖與連線

`PostgresLocker.Acquire` 的 Lock 保有獨占 SQL session，Release 同 session 解鎖。取消不略過有界清理；無法確認鎖狀態就丟棄連線，不交回可能持鎖的 Pool。Injected sql.DB 由部署組裝關閉。

`Apply` 使用 session advisory lock（PostgreSQL）或 `GET_LOCK`（MySQL）保護整個部署操作，包含 `Up` 在正式執行前的 `HasPending` 與版本表初始化。遷移 SQL 使用另一條部署連線，因此 Pool 必須允許至少兩條連線（未設定最大值亦可）。各模組 SQL 檔名版本在整個應用中唯一；使用者模組的最小版本必須大於其相依模組的最小版本，缺漏、循環、重複或倒序會在任何 DDL 前拒絕。

## 相容性檢查

框架模組若需在歷史初始版本前補跑獨立的相容性遷移，可在一份較低版號的 SQL 第一行宣告 `-- pangolin:preflight-for 3100002`（數字為同目錄第一個一般遷移的版本）。每個模組至多一份，目標錯誤會拒絕執行。此檔仍有獨立唯一版本、部署鎖、Goose 紀錄和 checksum，並納入必要版本檢查。模組相依排序仍驗證一般遷移的最低版本。相容性遷移可能早於相依表建立，必須自行辨識空庫並能重入。嚴格遞增模式仍拒絕補跑低版本。

`CheckCompatibility` 只讀，不執行遷移、不建表，供 API Ready 前使用：檢查最高已套用版本位於 `[minimum, maximum]`。只看最高版本無法發現「低於最高版本的缺漏」（例如已套用產品 `5000001`，但框架 `4930001` 尚未補跑），因此正式部署應以 `WithRequiredModules` 或 `CheckModulesCompatibility(ctx, modules)` 驗證完整版本集合與 checksum。遷移預設向前修復，不能以啟動 API 自動升級。`ScopeMigrations` 提供中立 `pangolin.resource_scopes` catalog，tenant-only 應用不載入組織 schema。

驗證：`go test ./persistence/migration` 及 `go test -tags=integration ./tests/integration/isolation`；雙部署與中斷復原必須使用真實 PostgreSQL，單純 SQL 字串測試不代表資料庫驗收完成。

## 部署資料轉換鎖

`AcquireDeploymentLock(ctx, db, dialect, key)` 和 `SQLRunner.Apply` 共用鎖。先等 Apply 返回，再以相同的 key 取得部署鎖。PostgreSQL／MySQL 需保留持鎖連線及資料交易連線。SQLite 只在同一程序內序列化，部署時須排除其他程序。取得成功後以獨立有界 context 呼叫 `Release`，保留操作及清理兩種錯誤。不可在業務 UOW 中使用。

### v0.11 開發版 Cron 遷移相容性

4960013 曾在開發分支出現多個 SQL 版本。執行器保留原校驗紀錄，只在 4960013 原檔與 4960016 補償檔的完整校驗碼都符合對應引擎時接受已知的中間版本。其他差異仍回傳 `SCHEMA_INCOMPATIBLE`。請勿清空校驗表或改寫已套用的 SQL。
