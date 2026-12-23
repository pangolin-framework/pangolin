# panGOlin Identity 實作計畫｜CaseSensitiveUsername

2026-12-17 · 狀態為提案（Planned） · 基線 `develop@5ffe763119a4c8077da3edf205d64f9980efc9ac` · `0.9.0-dev` · 前版對照 `v0.8.5`

## 1. 決策摘要

讓使用同一份 Identity 帳號資料的所有實例，在啟動時選定同一種使用者名稱比對規則。預設維持現行不分大小寫。啟用後，`Alice` 和 `alice` 可在同一唯一範圍內各自註冊、登入及刪除。兩者的密碼、帳號 ID 和 Session 各自獨立。只有 `Alice` 存在時，輸入 `alice` 也必須失敗。

**沿用帳號表與唯一鍵，另加一張單列設定表。** 即使所有名稱都是小寫或資料庫為空，也能明確判定部署模式。設定適用一份 Identity 儲存區，禁止依租戶、請求或 Feature Flag 臨時切換。既有 `UniquenessPerTenant`、`UniquenessGlobal`、`AllowOptionalEmail` 各自維持原意。這次不改唯一範圍，不新增更名、帳號合併、線上遷移或通用 CLI 功能。

採**離線切換**。先停止所有讀寫方，再由部署程序執行預檢、遷移與對帳，最後讓設定吻合的實例啟動。代價是維護時間和資料量相關。啟動檢查無法阻止已運行的舊程式繼續讀寫。無法確認已停機的部署不得切換。

本文件定義待實作行為與驗收條件。第 2 節為已完成的技術實驗。後文 API、錯誤與測試名稱均為提案，未修改正式需求、里程碑、發布版號或套件。

## 2. 已驗證的能力與限制

Go 1.27.4，Windows 主機，專案 CI 固定映像 PostgreSQL 18.7（en_US.utf8）、MySQL 8.4.13，專案驅動 SQLite 3.54.1。兩輪均使用實際資料庫與 [SQLRunner](../../persistence/migration/sql_runner.go)。現有 [Identity](../../modules/identity) 在基線與 `v0.8.5` 間沒有檔案差異。

| 實測 | 結果及設計依據 |
|---|---|
| 現行 Service 與暫存 Go overlay 的精確比對 Store | 三庫皆能保留原始拼法，分別登入兩個帳號，拒絕錯誤大小寫、交叉密碼及完全同名。Email、租戶及全域唯一性案例通過。先前 MemoryStore 實驗也通過雙帳號與交叉密碼案例。 |
| 只改讀寫演算法 | 原 `Alice` 只用 `alice` 查得到，還可插入第二個同拼法的 `Alice`。新舊讀取方共存時，舊方查 `Alice` 會取得 `alice` 的 ID，仍須通過後者的密碼驗證。 |
| 舊資料雙向回填 | 三庫均保留帳號 ID、租戶、範圍、名稱、密碼雜湊、Email、revision 與已登入 Session。反向碰撞時預檢攔截。強制略過預檢，先成功更新一筆再碰到唯一鍵，整筆交易回滾。 |
| Unicode 與空白 | SQL `LOWER('ÉLODIE')` 在 SQLite 得到 `Élodie`，用 Go 的 `élodie` 查無資料。另兩庫在此樣本與 Go 一致。MySQL [4800027](../../modules/identity/database/migrations_mysql/4800027_identity_v051.sql) 已改為 `utf8mb4_bin`。直接寫入尾端空白會在 MySQL 撞名，另兩庫允許。經 Service 去除空白後一致。 |
| 設定表探針 | 三庫均偵測缺 migration、缺表、缺列及模式不符，拒絕非法模式。重跑 Apply 保留已開啟的模式。MySQL 模擬 DDL 已成功、尚未寫入預設列後重跑成功。 |
| 交易與競爭探針 | 同一交易修改模式與一筆帳號鍵後注入失敗，兩者均回到原值。同一來源版本的兩次切換只有一次成功。反向切回後最早的舊請求仍被拒絕。變更未提交時，另一連線可見舊狀態。 |

第一輪測試帳號操作與資料回填，第二輪用候選 Goose migration、單列版本條件更新與獨立連線驗證設定機制。兩者尚未整合成正式產品。未宣稱已測正式建構子、整個 Host、程序崩潰、全部 Unicode、客製排序規則或大規模效能。第 7 節列出產品驗收責任。

## 3. 比對契約與公開 API

### 3.1 單一規則

在 `modules/identity/internal` 下以小型純函式共用規則，供 Service、MemoryStore、SQL Store 與部署工具使用。避免引入資料庫依賴或在多處複製轉換。沿用目前驗證長度、必填、Email 格式與 `@` 限制。

| 輸入 | `false`（預設） | `true` |
|---|---|---|
| 一般 username | `strings.ToLower(strings.TrimSpace(s))` | `strings.TrimSpace(s)`，保留大小寫 |
| 含 `@` 的登入識別字 | 依現行規則走 `email_norm` | 同左，禁止失敗後再試 username |
| 省略 username 且有 Email | 以正規化 Email 作為 username | 同左 |
| 帳號儲存 | `username` 留存去頭尾空白後的拼法，`username_norm` 存比對鍵 | 同左，普通名稱的鍵保留大小寫 |
| 未提供 Email | 依 `AllowOptionalEmail` 決定，SQL 空 Email 的唯一鍵保留 NULL | 同左 |

對合法 Email 型 username，兩模式的 username 鍵都維持原小寫規則，Email 修改仍依現有流程，遷移不從目前 Email 反推歷史名稱。一般名稱不做 Unicode 正規化、音標折疊或語系特殊比對。新增帳號即使直接呼叫 Store，也須先去除名稱頭尾空白，空名稱拒絕。現存異常拼法由預檢列出，不靜默改名。查找失敗與錯密碼均沿用 `ErrInvalidCredentials`，保留假雜湊驗證與 HTTP 錯誤遮罩。

### 3.2 組裝與一致性

以下為建議的 Go 呼叫形狀，`cfg` 已具備既有 KeyRing、Issuer、Audience 等必要依賴。

```go
cfg.CaseSensitiveUsername = true
store, err := iddb.NewStoreWithUsernameCase(ctx, pool, dialect, cfg.CaseSensitiveUsername)
if err != nil {
    return err
}
cfg.Store = store
service, err := identity.NewService(cfg)
```

- [service.go](../../modules/identity/service.go) 的 `identity.Config` 加入零值為 false 的欄位。由同一變數傳給 Store 和 Service。保留現行 `NewService`、`NewMemoryStore()`、`NewStore(db, dialect)` 簽章，舊 Store 建構子固定要求 false。新增 `NewMemoryStoreWithUsernameCase(bool)`，模式建構後不可改。MemoryStore 切換需重新建構並依目標規則重新載入，拒絕撞名。
- [types.go](../../modules/identity/types.go) 增加獨立能力介面 `UsernameCaseProvider`，方法 `CaseSensitiveUsername() bool`。不擴充現有 `Store` 必實作方法。兩個內建 Store 都宣告能力。Service 建構時比較模式，任何不符立即失敗。客製 Store 未宣告能力只能沿用預設 false，啟用 true 必須明確支援。包裝 Store 須轉送能力並自行負責實際儲存區的啟動檢查。
- [memory_store.go](../../modules/identity/memory_store.go) 共用建立索引、查找、刪除的鍵演算法，保留現有同步及範圍隔離。[database/store.go](../../modules/identity/database/store.go) 在 `CreateAccount`、`FindAccountByIdentifier` 套用同一規則，沿用現有 UOW Executor、參數化等值查詢、唯一約束及 `ErrConflict` 映射。未經驗證的 SQL Store 零值或結構字面值不可用於帳號建立或識別字查找。
- 審查 Register、Login、CreateExternalAccount、CreateExternalAccountWithOptions、OIDC 建帳、HTTP、測試替身及直接 Store 消費者。維持以 ID 連結 Session、Refresh、TOTP、OIDC 和授權。不得對 OIDC issuer、subject 或外部 ID 套用此規則。
- 新增公開欄位會影響未鍵名的 `Config{...}` 字面值，升級指南提供 keyed literal 寫法。舊 SQL 建構子新增有界唯讀 I/O，相容代價為部署前須套用新版 schema。舊資料庫不因預設 false 而略過檢查。

## 4. 設定持久化與啟動檢查

### 4.1 Schema

於 [modules/identity/database](../../modules/identity/database) 下 `migrations_postgres`、`migrations_mysql`、`migrations_sqlite` 各追加同版本 `4930002_identity_username_policy.sql`。此號在基線未占用，合併前對所有模組再查衝突。沿用 `MigrationsFor`、Goose 與既有版本表。禁止重寫已發布 migration。

| 欄位 | 約束及用途 |
|---|---|
| `singleton` | INTEGER PRIMARY KEY，CHECK 等於 1，一份帳號表共用一列 |
| `case_sensitive` | INTEGER NOT NULL，CHECK 僅允許 0 或 1 |
| `generation` | BIGINT NOT NULL，CHECK 大於 0，每次實際切換增加 1 |

以 `Dialect.Table("pangolin_identity", "username_policy")` 取得 PostgreSQL 的 `pangolin_identity.username_policy` 或 MySQL、SQLite 的 `pangolin_identity_username_policy`。建立表後只在首次部署且空表時初始化 `(1, 0, 1)`，空庫與舊庫一致。MySQL 使用交易型 InnoDB。DDL 與資料切換分開，不假定 DDL 可回滾。重跑未完成的初始化須核對既有表結構，已記錄完成卻缺列視為損壞，不自動補值。禁止 Down 清除模式資訊。

### 4.2 啟動判定

1. Host 在 Ready 前用實際部署的 migration 來源、版本表選項及必要模組清單呼叫 `CheckModulesCompatibility` 或配置 `WithRequiredModules`。檢查缺版及已記錄的 checksum，不只比較最高版本。沿用 [§8.4](../../design/panGOlin-framework_實作規範書.md#s-8.4)。
2. SQL Store 建構時在權威資料庫以有界 context 唯讀取得模式列，驗證恰有一列、欄位合法且符合要求。新建構子接受呼叫端 context，舊入口用有期限的相容包裝。只保存不可變的已驗證模式。啟動路徑禁止建表、修復、重算鍵或跟隨資料庫值自行改設定。
3. Service 比對 Config 和 Store 能力。任何階段不符、缺資料、讀取失敗或逾時，回傳可由 `errors.Is/As` 識別的錯誤，保留 cause，阻止實例 Ready。分清 `ErrUsernamePolicyMismatch`、`ErrUsernamePolicyInvalid`、底層連線錯誤及 `migration.ErrIncompatible`。僅在維運診斷顯示預期模式、實際模式及 generation。
4. 應用帳號僅需讀取模式，部署身分才可更新。PostgreSQL 核對 schema 使用權，MySQL 核對表權限。SQLite 依檔案及執行程序權限隔離，不承諾資料庫角色層級防護。禁止以讀取延遲副本判斷切換成功。

| Config | 內建 Store | 資料庫 | 結果 |
|---|---|---|---|
| false | false | 0 | 啟動，沿用小寫鍵 |
| true | true | 1 | 啟動，精確查找 |
| 任一 | 不同於 Config | 任一 | Service 建構失敗 |
| 任一 | 與資料庫不同 | 0 或 1 | SQL Store 建構失敗 |
| 任一 | SQL | 缺表、缺列、非法或不可讀 | 拒絕啟動，交由部署端處置 |

## 5. 既有資料遷移與復原

### 5.1 部署端契約

於 `modules/identity/database` 新增部署專用 Go API，由應用的維運入口呼叫。沿用專案 deployment runner 與相同資料庫的部署鎖。帳號表的跨範圍盤點只允許部署身分執行，不把此能力暴露給一般 Repository、HTTP 或業務 UOW。保留以下資料契約。

| 操作 | 輸入與回傳 |
|---|---|
| `InspectUsernameCase` | context、DB、dialect、現行 Uniqueness、目標模式。唯讀回傳來源模式、generation、總筆數、需改筆數、異常與衝突群組數、是否可切換。 |
| `MigrateUsernameCase` | 除上述輸入外必填預期來源模式與 generation。回傳原始與最終 generation、實際更新數、結果狀態。過期請求回報 `ErrUsernamePolicyStale`，禁止無條件重播。 |
| 衝突報告 | 以結構化 `(unique_scope, target_key)` 判重，受限報告提供 tenant ID 和 account ID、原因與截斷標記。一般日誌僅記操作者、執行識別、版本、方向、統計與結果。禁止輸出密碼雜湊、Email、Token、TOTP 或原始名稱。 |

**來源鍵與目標鍵均按第 3 節以 Go 計算。** 不使用 SQL `LOWER` 或依賴連線定序轉換。以既有 `unique_scope` 分組，全域帳號跨租戶判重。驗證來源鍵吻合、範圍符合部署既有唯一策略、名稱有效且無頭尾空白。包含停用、待核准、被拒絕、外部帳號，禁止只掃 active。若名稱異常、範圍混雜、來源鍵漂移或目標碰撞，整批停止。部署呼叫端必須明示現行 `Uniqueness`，不由 username 猜測。

### 5.2 執行順序與交易邊界

1. **準備。** 備份並驗證可還原，記錄來源版本、工具鏈、migration 及 fixture 校驗值。已具備模式表時可先試跑唯讀報告。確認維護時段，停止 API、Worker、排程、管理工具、舊實例、自動重啟及其他直連帳號的讀寫方，完成 drain。無法確認停機就中止。以部署 Runner 套用新增 schema 並驗證相容性。首次尚無模式表的部署先完成這一步，才能取得模式報告。
2. **預檢。** 在停機後重新執行 Inspect。允許先前試跑與最終結果不同，正式執行仍須重新比對。已是目標且來源版本吻合時，只在全量驗證通過後回報無變更，不增加 generation。空庫可走相同程序切換。啟用 true 的新環境也須先完成模式初始化。
3. **取得獨占權。** 在 schema Apply 釋放鎖後，使用同一部署鎖設定執行資料階段。PostgreSQL、MySQL 使用既有 Locker，持鎖連線與資料交易需可同時取得，避免連線池耗盡。SQLite 使用同一部署序列及單一維運程序，不能把程序內 mutex 視為跨程序鎖。所有引擎都必須在資料交易內檢查來源版本。
4. **同一交易切換。** 第一次寫入以 `WHERE singleton=1 AND case_sensitive=來源 AND generation=預期值` 更新模式並將 generation 加一。受影響列必須為 1。這筆設定尚未提交。交易內再次掃描來源資料並驗證，關閉 Rows 且檢查延遲錯誤後才可寫入。兩次切換即使回到原模式也不能重用舊 generation。
5. **回填及核對。** 只更新有變動的 `username_norm`。每筆以 `tenant_id + id + 舊鍵` 限定並檢查恰好一列，不改帳號名稱、狀態、時間戳、其他欄位及關聯資料。保留 DB 唯一約束為最後防線。提交前核對總數、實際更新數、逐筆目標鍵與模式。只提交一次。掃描採明確排序，僅保留必要欄位，設定記憶體、筆數與時間上限，超限整批拒絕並報告。禁止分批提交。
6. **提交後對帳。** 從獨立連線重讀模式、generation、帳號與關聯快照，核對所有目標鍵與唯一性。原有 Session、Refresh 家族、TOTP 和 OIDC 關聯須仍指向相同 ID。釋放鎖並保留清理錯誤。更新所有實例的啟動設定，驗證登入、拒絕錯誤拼法、Email、健康檢查後恢復流量。

### 5.3 故障與回復判準

| 情境 | 處置 |
|---|---|
| 來源異常或反向碰撞 | 唯讀預檢拒絕，維持原模式。以受限報告由資料擁有者處置後重跑。不得自動挑選保留者、刪除或合併帳號。 |
| 競爭、鎖逾時、取消、條件更新非一列、唯一鍵拒絕或提交前故障 | 中止並回滾模式與鍵，獨立連線對帳。用戶端可區分過期、忙碌、資料漂移與衝突。清理保留原始錯誤。 |
| Commit 回應遺失 | 保留 Unknown，暫停服務，不自動重試。待原交易完成或確認終止後，從權威庫比對來源與目標 generation、模式及全部鍵。全為目標才確認成功，全為來源且確認未提交才准重新預檢，其他情形保持停機並人工復原。 |
| 已提交但部署失敗 | 優先修正設定並前向恢復。若需退版，先用支援新策略的工具完成反向預檢、切換及對帳，再啟動舊版。若已存在大小寫變體，禁止直接切回 false 或只退二進位檔。 |
| 失去設定列或未完成 DDL | 拒絕 Ready，核對 migration 紀錄、schema 與備份。僅首次初始化中斷可依可重入腳本續作，既有部署不得以預設 false 推斷。 |

## 6. 實作順序與交付物

下表是本功能的依賴順序，正式交付映射依[里程碑規劃書](../../design/panGOlin-framework_里程碑規劃書.md)維護。先建立可失敗的驗收案例，再寫實作。不得先放空測試或調低基線。

| 順序 | 工作與檔案 | 完成條件 |
|---|---|---|
| 1. 契約與驗收 | 在[實作規範](../../design/panGOlin-framework_實作規範書.md) §7.4 定義 Identity 行為及錯誤，§8.4 記錄部署邊界，§13.6 增加命名情境。沿用 DATA-002／A59 與 INV-DB-002 的遷移要求。新需求按正式流程分配識別與唯一映射。 | 可重現原有撞名、缺回填、混用與反向衝突。舊 ID 與已發布 migration 保持不變。 |
| 2. 共用規則及記憶體實作 | 完成第 3 節的 Config、能力介面、Service、MemoryStore 與共享比對函式。 | 預設、啟用、刪除重建與客製 Store 契約通過，舊建構子仍能編譯。 |
| 3. SQL 遷移及啟動 | 追加三方言 migration、讀取模式、建構子與 SQL Store 對應實作。修正 [舊版升級測試](../../modules/identity/database/wave2_uow_upgrade_test.go) 在舊 schema 直接建新版 Store 的步驟，改由歷史 fixture 或舊版程式建資料。 | 三庫空庫與既有庫均可升級。舊 schema 或錯誤模式在服務接入前失敗。保留現有 FK、Session、TOTP 及 Refresh 驗證。 |
| 4. 部署工具 | 完成第 5 節預檢、單次交易切換、唯讀報告、故障注入與對帳。 | 並行請求最多一次提交。失敗結果可判定，Unknown 有獨立對帳路徑。 |
| 5. 整合回歸 | 更新 [三庫平台測試](../../tests/portability/platform_test.go) 與 [隔離環境](../../tests/portability/platform_integration_test.go) 的 MySQL 清理清單。新表須隨 fixture 重置。另檢查 [Identity UC](../../tests/usecases/modules/identity/identity_uc_test.go)、API Key、HTTP、OIDC 子模組、文件範例。 | 第 7 節三庫逐項有證據，不可用只有 SQLite 或 SQL 字串測試代替。 |
| 6. 公開契約與操作文件 | 核對 `tests/contract/api.json` 變更。同步兩個模組 README、AGENTS.md 索引、[運維手冊](../../docs/runbooks/operations.md)、升級說明、[使用者教學](../../docs/site/content/security/auth-modules/accounts.md) 及英文、日文 current。 | 列出相容性代價、可執行的組裝與遷移範例、預期結果與復原演練。保持已發布文件快照不變。 |

## 7. 正式回歸矩陣與放行條件

以下為待補或擴充的正式案例。除明列單元測試者，資料庫情境均在獨立 PostgreSQL 18.7、MySQL 8.4、SQLite 上分別執行。測試用獨立 DB 或檔案，使用 migration 身分部署，以實際應用身分驗證可讀性。順序依屏障控制，禁止依賴 sleep。各組結束核對資料並清理環境。

| 情境 | 必驗輸入與判定 |
|---|---|
| UC01 規則與能力（單元） | 兩種模式 × 兩種 Uniqueness × AllowOptionalEmail 開關。ASCII、É、空白、合法 Email 別名、空名稱、長度邊界。MemoryStore 刪除任一變體後另一個仍在，原名稱可再次建立。Service 與 Store 的四種組合、未宣告能力及包裝 Store。 |
| UC02 帳號及登入 | 同租戶依兩種順序插入 Alice／alice，精確模式各自取回正確 ID。錯誤大小寫、錯密碼、交換密碼拒絕，不簽發新 Session。完全同名只成功一次。跨租戶在 per-tenant 可並存，在 global 同鍵拒絕。無租戶 global 登入與正確租戶登入都驗 ID。 |
| UC03 替代入口 | 直接 Store、Register、HTTP login、外部帳號、OIDC 未綁定建立、Email 自動名稱、大小寫 Email 重複、更新 Email、含空白輸入。確認與既有申請核准、停權、MFA、授權及錯誤遮罩相容。 |
| UC04 歷史 schema | 空庫、真正前版 v0.8.5 程式產生的資料、既有 4400001 與 4800027 fixture 及支援矩陣宣告的更早來源。驗證追加版本、checksum、已有較高產品版本時的缺版、Apply 重跑、MySQL 建表後中斷再續。禁止只以新程式模擬所有歷史。 |
| UC05 啟動一致性 | 空庫初始化 false、初次設定 true 須先顯式切換。兩種相反組態、缺表、缺列、非法值、讀取逾時、權限不足、錯 checksum、字面值繞過。既有應用入口失敗不得改寫 DB 或進入 Ready。 |
| UC06 正向遷移 | 混合大小寫、純小寫、Unicode、無 Email、多租戶和不同狀態。驗證 dry-run 零變更，Apply 只更新有差異的鍵，舊程式查找錯位可重現，成功後用正確拼法登入。 |
| UC07 反向遷移 | 無衝突、同租戶撞名、跨租戶 global 撞名、per-tenant 同名、Unicode 撞名、髒鍵與空白異常。預檢及實作階段都要阻擋。報告可辨識衝突帳號、一般日誌無敏感資料。 |
| UC08 原子性與復原 | 在更新模式後、第一筆鍵後、最後一筆後、提交前取消或斷線，另測提交成功但確認遺失。核對模式、generation、全部鍵、總數與帳號關聯，不容許半套資料。測試重跑及不確定結果分流。 |
| UC09 併發 | 兩個部署程序同一來源 generation，最多一次提交。正反切換後拒絕過期請求。驗證鎖逾時、SQLite busy、無鎖洩漏。服務穩定運行時並行註冊同名與變體，唯一性以 DB 約束判定。UOW 內外分別驗證，不在同一 Executor 並行 SQL。 |
| UC10 保全與容量 | 提交後獨立連線比較主鍵、唯一範圍、帳號狀態與 revision、密碼雜湊、Session、Refresh、TOTP、OIDC。演練查詢、刷新、拒絕重播。以目標部署規模記錄筆數、耗時、峰值記憶體與交易空間，驗證超限回滾。未完成容量演練前不承諾停機時間。 |

### 驗證入口

在實作分支根目錄執行。API 簽章審查後才使用 `python scripts/contracts.py freeze-api`，逐項審閱差異。三庫測試須先依[開發指南](../../docs/guides/development.md)將 DSN 指向可清空的專用實例，平台測試會清除 fixture。下列命令是實作完成後的驗收入口。

```powershell
python scripts/contracts.py check
python scripts/release_manifest.py --check
python -m unittest discover -v -s tests/verification -p "test_*.py"
go test -count=1 ./modules/identity/... ./modules/apikey ./persistence/migration ./tests/portability
Push-Location modules/identity/oidc
try { go test -count=1 ./... } finally { Pop-Location }
go test -tags=integration -count=1 -v ./tests/portability -run '^TestRealThreeDatabasesFullPlatformPortability$'
```

新增三庫案例掛入上述平台入口或同步擴充 CI 選取條件，確認日誌實際列出三個引擎及所有新增子情境。自動化另跑受影響的 Use Case、OIDC 真庫及歷史升級測試。依[工程品質規範](../../design/panGOlin-framework_工程品質與防回歸驗證規範.md)綁定同 commit、來源 tag、fixture 校驗值、引擎與 driver 版本、設定及對帳輸出。必跑 skip 視為失敗。GitHub Actions 完成 Linux race、整體覆蓋率 ≥ 92%、各框架 production package ≥ 90%、契約、三語文件及既有完整 Gate 後，才可標 Verified。

## 8. 技術實驗重現

本機留存兩份獨立實驗，均在工作區的 Git 忽略目錄。第一輪 `.cache/verification/idcase-5ffe763/` 含 `README.md`、`run.py`、`probe.go`、`run-verified.log`。第二輪 `.cache/verification/idmode-5ffe763/` 含 `policy.go`、`policy.log`。這些本機檔案不隨 Git checkout 散布。正式測試須將第 7 節轉成可版本控制的測試。

1. 固定上述 commit。每輪各自建立全新的 Compose project，使用 [ci.yaml](../../deploy/compose/ci.yaml) 的 postgres、mysql，主機埠分別設 `PANGOLIN_M1_PG_PORT=26542`、`PANGOLIN_M5_MYSQL_PORT=26543`。兩輪不可共用帳號庫。啟動前確認埠空閒，啟動後核對容器及埠。
2. 第一輪從根目錄執行 `python .cache/verification/idcase-5ffe763/run.py replay`。既有 Store 先註冊 Alice，另以 overlay 保留原名鍵，重現缺回填，依範圍檢查新鍵並雙向切換。核對三個 PASS 與 SQL LOWER、尾端空白的預期差異。
3. 第二輪以獨立空目錄存放 SQLite 檔，執行 `go run -mod=readonly .cache/verification/idmode-5ffe763/policy.go <空目錄>`。先套用現行 migration 並寫入 Alice，再以 MapFS 追加第 4 節候選 migration。驗證初值、失敗回滾、兩請求單一勝者、重跑保留模式，以及 0 → 1 → 0 後 generation 為 3 且最初請求失效。
4. 每輪結束確認資源歸屬，僅移除該 project 的容器、網路、volumes 及一次性 SQLite 檔，保留探針和輸出。本次兩輪均已清理。
