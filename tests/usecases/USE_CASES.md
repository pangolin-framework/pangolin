# panGOlin Framework 使用案例測試清單（UC Catalog v1）

- 基線：`hotfix/v0.5.1` @ `bac63c0`（VERSION 0.5.1）
- 實作分支：`test/use-case-suite`（獨立 clone，不 push、不 merge）
- 目的：以「使用者實際怎麼用框架」為出發點，把每個模組的完整使用案例釘成可執行測試。**只寫測試，不修框架程式碼。**
- 權威順序：實作規範書（`design/panGOlin-framework_實作規範書.md`）＞本清單＞現有實作。本清單和規範衝突時以規範為準，並把差異記到 `deviations.md`；和實作衝突時讓測試維持紅燈，記到 `defects.md`。

---

## 0. 實作者強制規則（R1–R14）

| # | 規則 |
|---|---|
| R1 | **只能新增或修改測試相關檔案**：`tests/usecases/**`，以及 4 個可選 sub-module 內新增的 `*_uc_test.go`。禁止修改任何 production `.go`、migration、`scripts/`、`tests/quality/standard.json`、`.github/`、既有測試檔。 |
| R2 | 目錄：`tests/usecases/<area>/<module>/`（area 見 §2 標題，如 `kernel/di`、`persistence/uow`、`modules/webhook`、`journeys`）。套件名一律 `<module>_test`，**只透過公開 API 黑箱測試**。 |
| R3 | 命名：每個 UC 對應一個頂層測試 `TestUC_<MOD>_<NN>_<PascalSlug>`，例如 `TestUC_WH_03_RotateSecretDualSignature`。UC 內的變體一律寫成具名 `t.Run("<kebab-variant>")`。 |
| R4 | 每個 UC 至少要有 **4 類斷言**：①回傳值／`errors.Is`／`errors.As` 錯誤分類 ②用**獨立連線或另一個獨立 UOW** 讀回持久化狀態 ③副作用「有／無」（Outbox、Audit、Local Event、Job、Webhook Delivery、Broker 訊息）④失敗時零殘留。只斷言 `err == nil` 不算完成。 |
| R5 | 每個 UC 至少包含 **happy path＋一個濫用／負向情境＋一個邊界**（清單列出的變體是最低要求）。 |
| R6 | **多租戶雙胞胎 fixture**：凡涉及資料的 UC 都用 `t-alpha`、`t-beta` 兩個 tenant，加上相同 resource ID 和大小寫變體（`T-ALPHA`、`Inv-1`／`inv-1`），並斷言不會跨租戶外洩。 |
| R7 | **引擎矩陣**：標示 `S/P/M` 的 UC 透過 `ucharness.ForEachEngine` 跑 SQLite／PostgreSQL 18.7／MySQL 8.4。SQLite 一定要跑；PG／MySQL 依 `tests/portability` 現行的 DSN 環境變數慣例接入。設定 `PANGOLIN_UC_REQUIRE_ALL_ENGINES=1` 時，缺任一引擎直接 **FAIL（不是 skip）**。 |
| R8 | **併發**：用 barrier（同一個 start channel 同時放行）啟動 ≥ 8 個 goroutine。全部 UC 都要能通過 `-race -count=3`。 |
| R9 | **時間決定性**：一律注入模組提供的 `WithClock`／可控 clock。禁止用 `time.Sleep` 做同步（最多 50ms 的輪詢退避，且要有上限）。 |
| R10 | **紅燈政策**：框架缺陷造成失敗時，測試保持紅燈，在測試上方加 `// DEFECT(UC-XXX-NN): <一句話>`，並登記到 `tests/usecases/defects.md`。禁止 `t.Skip` 掩蓋缺陷；只有「非必要模式下缺外部服務」可以 skip，而且訊息要以 `UC-ENV:` 開頭。 |
| R11 | **API 缺口**：清單要求的行為如果沒有公開 API 可以觸發，不要偷看內部實作，在 `defects.md` 標成 `API-GAP` 後繼續下一個 UC。 |
| R12 | Git：只在 `test/use-case-suite` 上本地 commit，每完成一個 area 就 commit 一次（`test(uc): <area> use cases`）。禁止 `git push`、merge、rebase 其他分支、改 tag、`--no-verify`、`PANGOLIN_SKIP_PREPUSH`。 |
| R13 | Docker：主工作區可能正在跑 `local_ci.py`。只能用自己的 compose project（`-p pangolin-uc`）和非預設 port。禁止對其他 project 執行 `down`／`rm`。 |
| R14 | 優先序：先完成**所有模組的 P0**，再做 P1，最後 P2。每完成一個 area，回報進度（UC 綠／紅／API-GAP 數量）。 |

### 0.1 交付物

1. `tests/usecases/USE_CASES.md`：本清單原文（第一個 commit）
2. `tests/usecases/internal/ucharness/`：共用骨架（§1）
3. 所有 UC 測試檔
4. `tests/usecases/manifest.json`：每個 UC 一筆 `{ "id", "priority", "test", "subtests", "engines", "status": "pass|fail|api-gap|env-skip", "spec": ["A07","IDEM-001"] }`
5. `tests/usecases/defects.md`：表格欄位為 `UC-ID | 需求 ID | 現象 | 重現指令 | 失敗輸出摘錄 | 嚴重度(Critical/High/Medium/Low)`
6. `tests/usecases/deviations.md`：清單與規範衝突的地方
7. `tests/usecases/README.md`：怎麼執行（SQLite 快速模式、三庫模式、外部服務模式）

### 0.2 層級代號

`U` 純 Go 黑箱（無 DB）・`I` 真實 DB 整合・`H` HTTP 端到端（httptest＋真實 `transport/http` Pipeline）・`X` 外部服務（NATS／Redis／S3／Node SignalR client）・`C` CLI 子程序。引擎：`S` SQLite、`P` PostgreSQL、`M` MySQL。

---

## 1. 共用測試骨架 `ucharness`（先做，P0）

| 元件 | 要求 |
|---|---|
| `ForEachEngine(t, fn)` | 回傳 `Env{Name, DB *sql.DB, Dialect, Resource, NewUOW(defaults)}`。每個 subtest 用獨立 schema 或 DB（PG schema／MySQL database／SQLite temp file），並在 `t.Cleanup` 清除。 |
| `Migrate(t, env, sources...)` | 以 `migration.New(..., JoinFS(...))` 套用**真實框架 migration**，不能手寫 DDL 取代。 |
| `Actors` | 透過真實 `tenancy.Resolver`／`scope.Registry`／`identity.Pipeline` 建立可信 context（`AsUser(t, tenant, user)`、`AsService`、`AsHost`）。**禁止手工拼 binding struct。** |
| `Observer` | 獨立連線讀回：`Count(table, where, args)`、`Row(...)`，不經過被測 UOW。 |
| `FaultResource` | 實作公開 `uow.Resource`，可注入 Begin、Commit 失敗、Commit Unknown、Rollback 失敗、連線中斷。 |
| `Barrier(n)` | 同時放行 n 個 goroutine，回傳收集錯誤用的 helper。 |
| `Clock` | 可前進、可跳到 DST 邊界。 |
| `HTTPApp` | 組裝真實 `transport/http.NewEndpoints`＋`NewPipeline`＋測試用 JWT IdP（`internal/testkit/idp`）。 |
| `RecordingBroker` | 實作 `distributed.BrokerPublisher`，可設定 ack／nack／unroutable／timeout。 |

---

## 2. 模組使用案例

> 每列格式：**UC-ID [優先序][層級:引擎] 使用情境 → 必驗結果**（括號內是對映的規範案例或需求）

### 2.1 kernel

#### kernel/ambient（AMB）
- UC-AMB-01 [P0][U] 在 ctx 綁定值，子 ctx 讀得到、父 ctx 不變；巢狀覆寫在退出後還原（Copy-on-Write）。
- UC-AMB-02 [P0][U] 兩個同型別的 `Var` 互不可見；用 `context.WithValue` 偽造也讀不到。
- UC-AMB-03 [P1][U] 從同一個父 ctx 開 16 個 goroutine 各自綁定，彼此不可見，`-race` 乾淨。
- UC-AMB-04 [P1][U] `ScopeResult` 的 fn 回錯時，錯誤原樣傳回、結果為零值。
- UC-AMB-05 [P2][U] 1000 層巢狀綁定讀取正確。

#### kernel/config（CFG）（A47、CFG-001）
- UC-CFG-01 [P0][U] 同一個 key 在預設值、檔案、環境變數、CLI 四層都有值 → 取最高層；拿掉高層後逐層退回。
- UC-CFG-02 [P0][U] 必要鍵缺漏或空字串 → Load 失敗、錯誤點名 key，訊息不含 secret 值。
- UC-CFG-03 [P0][U] JSON 重複 key → `ErrDuplicateKey`；非法 JSON → `ErrJSON`。
- UC-CFG-04 [P1][U] dotnet 風格環境變數 `A__B` 能攤平；大小寫不同的重複 env key → `ErrDuplicateEnvKey`；非法 style → `ErrInvalidEnvStyle`。
- UC-CFG-05 [P1][U] `URL("https")` 拒絕 `http://`、`file://` 和空 host。
- UC-CFG-06 [P1][U] 驗證失敗時，錯誤字串和 log 都不含 secret（以 `Secret: true` 規則斷言）。
- UC-CFG-07 [P2][U] 封存後的 Reader 不能被外部修改（修改取回的 map／slice 不影響後續讀取）。
- UC-CFG-08 [P0][U] 可重排 `config.Builder` 後加入覆寫前者，支援 `Insert`／`Remove`；nil ctx/provider 與越界索引拒絕；五層 `NewLoader` 將 `secrets` 置於 `file` 與 `environment` 之間。
- UC-CFG-09 [P0][U] 多來源 Secrets 透過 `RouterStore` 與 `ChainStore` 解析；非 `ErrSecretNotFound` 後端錯誤立即 fail-closed 不退回；未知 scheme 與非法 JSON mapping（非字串／空 ref）拒絕。
- UC-CFG-10 [P0][U] `DirStore`（`os.OpenRoot`）與 `UserSecretsStore`（家目錄 `0600` JSON 檔）支援 CRUD／List；阻擋路徑穿越與損毀 JSON 覆寫；可選缺少目錄回傳 `ErrSecretNotFound` 與空清單。
- UC-CFG-11 [P0][U] `oskeyring` 公開契約驗證與 `runtime.Options.ConfigBuilder` 整合；強制執行 `StartupRules()`、拒絕與 legacy `sources` 混用、驗證空白/控制字元與 Windows 2560 bytes 上限常數。

#### kernel/di（DI）（A46、MOD-003）
- UC-DI-01 [P0][U] Singleton 每次解析是同一個實例；Transient 每次是新的；Operation 在同一 scope 內相同、跨 scope 不同。
- UC-DI-02 [P0][U] 缺 Provider 或有循環 → 封存前失敗，錯誤含依賴路徑。
- UC-DI-03 [P0][U] 沒有明示替換的重複註冊 → 失敗；明示替換成功且記錄原因。
- UC-DI-04 [P0][U] 封存後再註冊 → 失敗。
- UC-DI-05 [P1][U] Factory 回錯時保留 cause（`errors.Is`）。
- UC-DI-06 [P0][U] Scope 關閉時 cleanup 以反序各跑一次；cleanup 逾時有界；cleanup 錯誤不蓋掉主錯誤。
- UC-DI-07 [P0][U] Singleton 依賴 Operation 物件（captive dependency）→ 被拒絕。
- UC-DI-08 [P1][U] 16 個 goroutine 同時解析同一個 Singleton → 只建構一次。

#### kernel/module（MOD）（A01、A46、A74）
- UC-MOD-01 [P0][U] 從 root 自動閉合依賴圖；拓撲順序穩定，同層依名稱排序。
- UC-MOD-02 [P0][U] 重名、缺依賴、版本不相容、循環 → 都失敗並列出路徑；以計數 spy 證明沒有任何 Start 被呼叫。
- UC-MOD-03 [P0][U] 全部 PreConfigure → 全部 Configure → 全部 PostConfigure → 封存 → 依序 Start；記錄完整呼叫軌跡並比對。
- UC-MOD-04 [P0][U] 跨模組契約：擁有者 `AddAndExport*`，有直接依賴的消費者解析成功；沒有依賴邊的解析失敗；未 Export 的私有服務其他模組解析不到。
- UC-MOD-05 [P1][U] `OpenScope` 內的 Operation 服務在 scope 關閉時清理。
- UC-MOD-06 [P0][U] 宣告 `RequiredScopeKinds` 但缺 Provider → 拒絕啟動。
- UC-MOD-07 [P1][U] 生命週期 hook panic 時，保留原始 panic 值。

#### kernel/runtime（RUN）（A02、A15、OPS-001）
- UC-RUN-01 [P0][U] 3 個模組，第 3 個在取得部分資源後 Start 失敗 → 它自己清理；前兩個反序 Stop；不報 Ready。
- UC-RUN-02 [P0][U] 正常停機：先 readyz=false、停止接新工作 → Drain WorkGroup → 有界取消 → 反序 Stop；每個資源只關一次。
- UC-RUN-03 [P0][U] 執行中工作超過 Drain 期限 → ctx 被取消，Stop 在期限內返回。
- UC-RUN-04 [P1][U] Participant 啟動失敗 → 已啟動的部分回收。
- UC-RUN-05 [P1][U] StartupCheck 失敗 → 不 Ready、Participant 不啟動。

#### kernel/app（APP）
- UC-APP-01 [P0][H] `app.Run` 以 Sources／Roots／Participants 啟動一個小應用 → 能服務一個 HTTP 請求 → ctx 取消後正常返回 nil。
- UC-APP-02 [P0][U] 組態非法 → 在任何模組 Start 前失敗。
- UC-APP-03 [P1][U] StartupChecks 回錯 → Run 回傳包裝後的 cause。

#### kernel/vfs（VFS）
- UC-VFS-01 [P1][U] 後面的模組覆蓋前面同路徑的檔案，未覆蓋的檔案繼承。
- UC-VFS-02 [P0][U] `../` 路徑穿越或非法 prefix → `ErrInvalidPrefix`／拒絕。
- UC-VFS-03 [P2][U] 不存在 → `fs.ErrNotExist`；`fs.WalkDir` 的合併視圖順序穩定。

### 2.2 domain／application

#### domain（DOM）
- UC-DOM-01 [P1][U] `StampCreated`／`StampUpdated` 寫入時間與 actor；actor 為空時依契約拒絕。
- UC-DOM-02 [P0][U] 版本：初始值 1；`ValidateExpectedVersion(0/-1)` 錯誤；`StampNewVersion` 遞增。
- UC-DOM-03 [P1][U] 軟刪除 → 還原生命週期；重複刪除依契約處理。
- UC-DOM-04 [P1][U] ExtraProperties：定義型別後，型別不符 → `ExtensionValidationError` 列出所有違規；未定義的屬性被拒；JSON 來回一致。

#### application（APPL）（A13、A19）
- UC-APPL-01 [P0][I:S P M] `Command` 開可寫交易；`Query` 開唯讀交易，在 Query 裡寫入 → 被拒且無資料。
- UC-APPL-02 [P0][I:S] `AuthorizedCommand` 被拒 → `PERMISSION_DENIED`，callback 未執行，Begin 次數 = 0（用 FaultResource 計數）。
- UC-APPL-03 [P0][I:S] `CommandResult` Commit 失敗 → 不回傳結果。
- UC-APPL-04 [P0][I:S P M] `Runner`＋`CommandSpec` 冪等：重送回傳已保存結果、業務只執行一次；同 key 不同 payload → 衝突。
- UC-APPL-05 [P1][I:S] callback panic → 回滾並重拋同一個 panic 值。

### 2.3 persistence

#### persistence/database（DB）
- UC-DB-01 [P0][I:S P M] 用 `EntityMeta[T]` 做 CRUD、filter、sort、分頁；limit 超過 `DefaultMaxLimit` 依契約夾限或拒絕。
- UC-DB-02 [P0][I:S P M] 樂觀鎖：過期版本 → `IsConflict`；2 個 goroutine 用同一版本更新 → 恰好一個成功（A10）。
- UC-DB-03 [P0][I:S P M] 唯一鍵衝突 → 三庫的 `IsUniqueViolation` 都是 true；查無資料 → `IsNotFound`。
- UC-DB-04 [P0][I:S P M] Owner 隔離：ScopeAware 表只回 owner 的資料；`ResolveOwner` 要求未綁定的 scope → 錯誤。
- UC-DB-05 [P0][I:S] 沒有 UOW 時呼叫 `Current(ctx)` → 錯誤；`CurrentWithScope` 回傳目前綁定的 scope。
- UC-DB-06 [P0][I:S P M] **設定驅動可攜性**：同一份 repository 程式碼只換 `database.driver`，三庫結果一致；未知 driver → `ErrUnsupportedEngine`。
- UC-DB-07 [P0][I:S P M] 非法 QuerySpec（未知排序欄位、欄位名注入字串）→ `ErrInvalidQuerySpec`，SQL 中不出現注入字串。
- UC-DB-08 [P1][I:S P M] 時間戳以 UTC 來回保留到微秒精度；bool 解析一致。
- UC-DB-09 [P1][U] `Admit`：引擎不支援的能力（例如在 SQLite 要求 RLS）→ `ErrCapabilityRequired`。

#### persistence/datafilter（DF）
- UC-DF-01 [P0][I:S P M] 軟刪除 filter 預設隱藏已刪除資料；在 `Disable` callback 內可見，離開後恢復。
- UC-DF-02 [P0][U] 受保護的 filter 無法被一般程式碼停用。
- UC-DF-03 [P1][U] 巢狀 enable／disable 範圍正確；並行 goroutine 互不影響。
- UC-DF-04 [P2][U] 非法 filter 型別 → `ErrInvalidFilterType`。

#### persistence/uow（UOW）（A03–A44；完整心智模型見 AGENTS.md「工作單元」）
- UC-UOW-01 [P0][I:S P M] Required 巢狀：只 Begin 一次、Commit 一次；內層更新後外層回錯 → 兩個 repository 的修改都回滾（A03）。
- UC-UOW-02 [P0][I:S P M] 內層失敗、外層吞錯回 nil → `UOW_ROLLBACK_ONLY`，資料和 Outbox 都不存在；再測顯式 `SetRollbackOnly`（A22）。
- UC-UOW-03 [P0][I:S P M] RequiresNew：父子各自持有交易和連線；子提交後父回滾，子資料仍在；父捕捉子錯誤後成功，父資料在、子資料不在（A23–A25）。
- UC-UOW-04 [P0][I:P M] 同一個父 Scope 下 8 個 goroutine 平行 RequiresNew，共用無狀態 repository → 全部成功，沒有誤用父 Executor。
- UC-UOW-05 [P0][I:S] `uow.Detach(ctx)` 建立獨立頂層操作並重新 admission。
- UC-UOW-06 [P0][I:S P M] 可寫 root 下開唯讀 Required：查詢可以，Insert 被拒且 root 變成 rollback-only（A43）。
- UC-UOW-07 [P0][I:S] Required／RequiresNew 想切換 tenant、principal 或 scope → `UOW_TENANT_MISMATCH`／`UOW_IDENTITY_MISMATCH`／`UOW_SCOPE_MISMATCH`，沒有第二次 Begin（A44、A76）。
- UC-UOW-08 [P0][I:S P M] 沒有 Scope 時 repository 連讀都拒絕；沒有可寫交易時寫入被拒；不會退回 pool autocommit（A20）。
- UC-UOW-09 [P0][I:S P M] 同一個 Executor 平行查詢 → `UOW_BUSY`；Rows 未關閉也算占用；`Rows.Err` 延遲錯誤導致不提交（A30）。
- UC-UOW-10 [P0][I:S] `SaveChanges` 只 flush：之後外層失敗仍回滾，Local Event 和完成回呼都還沒執行（A31）。
- UC-UOW-11 [P0][I:S P M] 完成順序：Local Event → Outbox → Audit → Commit 一次。分別在 Handler、Outbox、Audit 階段注入失敗 → 全部回滾（A04）。
- UC-UOW-12 [P0][I:S] Commit Unknown → `UOW_COMMIT_UNKNOWN`，OnCompleted 不執行，不被標成 RolledBack，callback 不重跑（A33、A40）。
- UC-UOW-13 [P0][I:S] callback 已寫入後取消 ctx 再回 nil → 不 Commit；清理使用獨立且有界的 ctx（A29、A34）。
- UC-UOW-14 [P1][I:S] 期限：最早的 deadline 生效；內層不能延長父期限（A28）。
- UC-UOW-15 [P0][I:S] callback panic → 回滾、重拋同一個值、連線不洩漏（A35）。
- UC-UOW-16 [P0][I:S] OnCompleted 只在確認 Commit 後各跑一次；回呼回錯、panic 或逾時都不改寫結果，後續回呼照跑（A36、A37）。
- UC-UOW-17 [P1][I:S] 生命週期觀察器：OnFailed 只在失敗時跑一次，OnDisposed 每次都跑一次（A38）。
- UC-UOW-18 [P0][U] Options 驗證：負 timeout、未知 enum、nil callback、未知 Propagation → `UOW_OPTIONS_INVALID`，callback 和 Begin 次數都是 0（A18、A27）。
- UC-UOW-19 [P1][I:S] 同一個 root 取得兩個不同 DB resource key → `UOW_RESOURCE_MISMATCH` 並回滾（A41）。
- UC-UOW-20 [P1][I:P] pool 只有 1 條連線時開 RequiresNew → 在期限內失敗，不會無限等待；深度上限生效（A26）。
- UC-UOW-21 [P0][U] 錯誤分類：`errors.Is`／`As` 可辨識，帶 ScopeID／OperationID；公開 detail 不含 DSN、SQL、Token（A42）。
- UC-UOW-22 [P1][I:S] 重用已結束 scope 的 ctx → `Current` 為 false、Executor 回 `UOW_CLOSED`（A17）。
- UC-UOW-23 [P1][I:S P M] `NewRoutingManager` 依 tenant 路由到正確的 Resource。
- UC-UOW-24 [P0][I:S] DB 已回覆 Commit 成功後才取消 ctx → 資料和 Outbox 都在，不會出現第二次 Commit（A39）。

#### persistence/idempotency（IDEM）（A07、A60、A61、A81）
- UC-IDEM-01 [P0][I:S P M] 首次執行時，結果與業務在同一交易保存；重送回傳已保存結果，業務計數 = 1。
- UC-IDEM-02 [P0][I:S P M] 8 個同 key、同 payload 併發 → 恰好 1 次業務效果，其他得到重播或 `ErrInProgress`。
- UC-IDEM-03 [P0][I:S P M] 同 key、不同 payload → `ErrConflict`。
- UC-IDEM-04 [P0][I:S] 持有 key 的交易回滾 → key 可以重新使用。
- UC-IDEM-05 [P0][I:S P M] 同一個 key 在不同 tenant、Org、principal、operation 下各自執行一次，不會互相回傳結果。
- UC-IDEM-06 [P0][I:S] 過了保存期限 → `ErrExpired`；其他 principal 查詢 → 拒絕；撤權後重播 → 拒絕。
- UC-IDEM-07 [P1][U] `CanonicalFingerprint` 不受 key 順序和空白影響；非 JSON 依契約處理。
- UC-IDEM-08 [P1][I:S] Commit Unknown 之後用原 key 對帳：有結果就回傳；查無結果不能視為「確定失敗」。

#### persistence/migration（MIG）（A59、DATA-002）
- UC-MIG-01 [P0][I:S P M] 空 DB 依模組依賴順序套用全部框架 migration，ledger 完整。
- UC-MIG-02 [P0][I:S P M] 重複執行 → 不重複套用。
- UC-MIG-03 [P0][I:P M] 兩個 runner 用 barrier 同時執行 → 全域鎖序列化，每個版本只套用一次。
- UC-MIG-04 [P0][I:S P M] 先套用到 `4800008`（前一版）再升級到 `4800035` → 成功，舊資料保留。
- UC-MIG-05 [P0][I:S] API 相容性檢查：schema 低於最低版本 → `ErrIncompatible`、不 Ready，API 不會自行遷移。
- UC-MIG-06 [P1][I:S P M] 已套用的 migration 內容被竄改（checksum 不符）→ 拒絕。
- UC-MIG-07 [P1][I:M] 非 root 的 migration 使用者在 `log_bin=ON` 時可以建立 trigger（依文件要求的 `log_bin_trust_function_creators`）。

#### persistence/seed（SEED）
- UC-SEED-01 [P0][I:S P M] `EnsureEntities` 只插入缺少的資料；第二次執行 Report 顯示 0 變更。
- UC-SEED-02 [P1][I:S] 已軟刪除的資料，搭配 `WithRestoreSoftDeleted` 會被還原。
- UC-SEED-03 [P0][I:S P M] `TenantTarget` 逐 tenant 隔離；Host target 分開。
- UC-SEED-04 [P1][I:S] Contributor 依序執行；某一步失敗只回滾該步；非法 contributor → `ErrInvalidContributor`。

#### 引擎 Adapter（PG／MY／SQ）
- UC-PG-01 [P0][I:P] RLS：應用 role 沒有 BYPASSRLS；SQL 漏寫 tenant 條件時仍只回本 tenant 的資料（A56）。
- UC-PG-02 [P0][I:P] 跨 tenant 的複合 FK 寫入失敗且無殘留；同 tenant 成功（A57）。
- UC-PG-03 [P0][I:P] pool 重用連線時，transaction-local 設定不會殘留到下一個 tenant（A09）。
- UC-PG-04 [P1][I:P] `MapError` 正確對映 unique、serialization、deadlock。
- UC-MY-01 [P0][I:M] `Open` 強制 `ClientFoundRows`、`ParseTime`、UTC；DSN 想覆寫這些參數時依契約處理。
- UC-MY-02 [P0][I:M] ID 大小寫敏感：`abc` 和 `ABC` 是不同資料（collation）。
- UC-SQ-01 [P0][I:S] 8 個併發寫入者 → 不出現 `SQLITE_BUSY`（BEGIN IMMEDIATE＋busy_timeout）。
- UC-SQ-02 [P1][I:S] 外鍵強制生效。

#### persistence/tenantdb（TDB）
- UC-TDB-01 [P0][I:S P] 有獨立 DB 的 tenant 路由到自己的 pool，共用 tenant 路由到預設 pool；兩邊資料互不可見。
- UC-TDB-02 [P0][I:S] DSN 以 keyring 加密保存，DB 中找不到明文。
- UC-TDB-03 [P1][U] `PoolCache` 淘汰時 pool 只關一次；16 個併發開啟同一個 tenant 只建立一個 pool。
- UC-TDB-04 [P0][I:S] tenant 狀態為 suspended 或 deleted → 拒絕路由。
- UC-TDB-05 [P2][I:S] 批次遷移多個 tenant DB 時，BatchReport 列出部分失敗。

#### persistence/bob（sub-module，BOB）
- UC-BOB-01 [P1][I:S P] bob 查詢在 UOW Executor 內執行，回滾即丟棄。
- UC-BOB-02 [P1][I:S] 在 UOW 外使用 → 被拒絕。

### 2.4 security

#### security/identity（IDN）
- UC-IDN-01 [P0][U] 多個 verifier 的 Pipeline：第一個符合的完成驗證；同時帶兩種憑證 → AMBIGUOUS。
- UC-IDN-02 [P0][U] 憑證超過 `MaxCredentialBytes` → 拒絕。
- UC-IDN-03 [P1][U] MFA Challenge／Pending 狀態正確傳遞給呼叫端。
- UC-IDN-04 [P0][I:S] 代入身分：有權限的 actor → `Identity`=被代入者、`Actor`=真實操作者、`IsImpersonating`=true；無權限 → `ErrImpersonationDenied`；代入時脫離進行中的 UOW。

#### security/authn（AUTHN）（A12、SEC-001）
- UC-AUTHN-01 [P0][H] 合法 RS256 通過；過期、iss／aud 錯誤、`alg=none`、HS256 混淆、簽章錯誤 → 401，Use Case 未執行。
- UC-AUTHN-02 [P0][H] JWKS 輪替：新 kid 依 KeyPolicy 取得；大量未知 kid 不會造成 JWKS 請求風暴（刷新間隔生效）。
- UC-AUTHN-03 [P0][I:S] `KeyRingJWT` 簽發和驗證；輪替後舊 token 在退役前仍有效；撤銷的 key 簽的 token 被拒。
- UC-AUTHN-04 [P1][U] `ServiceAuthenticator` 只接受服務 principal。

#### security/keyring（KR）
- UC-KR-01 [P0][U] 加解密來回一致；AAD 換成另一個 tenant → 解密失敗（防止密文搬移）。
- UC-KR-02 [P0][I:S P M] Rotate 後，新加密用新 key、舊密文仍可解；Revoke 後依契約拒絕。
- UC-KR-03 [P0][I:S P M] DB store 的金鑰材料以 wrapper 加密，資料表中沒有明文。
- UC-KR-04 [P0][U] `SecretBytes`／`Key` 經 `fmt %v`、`%+v`、JSON、log 輸出時一律遮罩。
- UC-KR-05 [P1][U] 從 config 載入 StaticStore；金鑰長度錯誤 → 拒絕。
- UC-KR-06 [P1][I:S] AutoInit 在併發下只建立一把 key。

#### security/policy（POL）（A13、A58、SEC-002、SEC-003）
- UC-POL-01 [P0][U] 預設拒絕；使用者明確 deny 勝過角色 allow。
- UC-POL-02 [P0][I:S P M] tenant A 的授權不適用於 tenant B。
- UC-POL-03 [P0][U] Feature 開啟不會授予權限。
- UC-POL-04 [P1][U] 授權使用未註冊的權限碼 → `ValidateGrant` 錯誤；權限階層的父子推導正確。
- UC-POL-05 [P0][I:S P M] Manager 授權／撤權持久化；撤權後下一次檢查立即生效。
- UC-POL-06 [P0][H] 管理 HTTP：沒有 permissions.read／manage → 403；不能自我提權。
- UC-POL-07 [P0][I:S] Host 跨租戶路徑獨立且留下稽核；一般身分以空 tenant 或 filter override 都拿不到全租戶權限。
- UC-POL-08 [P1][U] `Require` 時權限通過但 ResourcePolicy 拒絕 → 拒絕。

#### security/scope（SCP）（A73–A75）
- UC-SCP-01 [P0][U] ScopeRef 要 tenant＋kind＋id 全部相同才相等；tenant kind 的 id≠tenant → 非法。
- UC-SCP-02 [P0][U] `Select` 的 route 與 header 衝突 → `ErrHintConflict`。
- UC-SCP-03 [P0][U] 同一個 kind 重複註冊 Provider → 錯誤；缺 kind → `ErrKindUnsupported`。
- UC-SCP-04 [P0][I:S] `Admit` 重新檢查 revision；權威來源掛掉 → `ErrAuthorityUnavailable`（fail-closed）。
- UC-SCP-05 [P0][U] Provider 回傳的 tenant 和請求不同 → 拒絕綁定。
- UC-SCP-06 [P1][U] `MatchOwner` 不相符 → `ErrDenied`。

### 2.5 tenancy（TEN）（A08、TEN-001）
- UC-TEN-01 [P0][H] header 或 route 的 tenant hint 和 principal 不同 → 在業務存取前拒絕。
- UC-TEN-02 [P0][I:S P M] 有效成員 → 安裝 binding，`Identity` 讀得到。
- UC-TEN-03 [P0][I:S P] tenant 停用或暫停 → 拒絕。
- UC-TEN-04 [P0][H] SingleTenant 模式：其他 hint 一律拒絕，沒帶 hint 使用預設 tenant。
- UC-TEN-05 [P1][U] Host tenant 操作只允許 host principal。
- UC-TEN-06 [P1][I:S P M] `t-alpha` 和 `T-ALPHA` 被視為不同 tenant。

### 2.6 modules/organization（ORG）（A82–A95）
- UC-ORG-01 [P0][I:S P M] 建立 enterprise 和 standalone org；把 org 掛到 enterprise；跨 tenant 掛載、多個父層 → 拒絕（A83）。
- UC-ORG-02 [P0][I:S P M] 同一個使用者加入多個 org，各自角色獨立；撤掉其中一份不影響另一份（A84）。
- UC-ORG-03 [P0][I:S] Enterprise owner 讀不到 org 的內容（A85）。
- UC-ORG-04 [P0][I:S] member／owner／enterprise owner × allow／deny／feature 授權矩陣；自我提權被拒（A86）。
- UC-ORG-05 [P0][I:S P M] 治理變更和 Audit、Outbox 原子提交；在每個階段注入錯誤 → 全部回滾（A87）。
- UC-ORG-06 [P0][I:S] Bind 之後、admission 之前撤權 → 新 admission 被拒（A88）。
- UC-ORG-07 [P0][I:S P M] org 在 enterprise 間轉移後保留 ID 且 revision 更新；刪除非空 enterprise → 409（A89）。
- UC-ORG-08 [P0][I:S P M] 不能移除最後一位 owner；tenant 撤權造成 ownerless → 範圍停用，可受稽核地恢復（A90）。
- UC-ORG-09 [P1][I:S] 替代 Provider 跑同一份契約 → 結果相同（A91）。
- UC-ORG-10 [P0][I:S] 已有 org 資料時降級成 tenant-only → 不 Ready（A92）。
- UC-ORG-11 [P1][I:P] 在既有 tenant-only 資料上啟用 org profile → 回填為 tenant owner，沒有寬鬆的 RLS policy 殘留（A93）。
- UC-ORG-12 [P0][H] 管理 HTTP 端到端，錯誤一律 problem+json。
- UC-ORG-13 [P2][U] Bundle 匯出／匯入並 Reconcile 一致。
- UC-ORG-14 [P1][C] 用 `go list` 證明 tenant-only 的建置圖不 import organization（A82）。

### 2.7 events

#### events/local（LEV）（A55、EVT-008）
- UC-LEV-01 [P0][I:S] 先依 Priority、再依註冊順序；Handler 新發的事件依 FIFO 處理。
- UC-LEV-02 [P0][I:S] Handler 新增的資料和原交易同生死；Handler 失敗 → 全部回滾。
- UC-LEV-03 [P0][I:S] 超過事件數或深度上限 → `ErrEventLimit`／`ErrDepthLimit` 並回滾。
- UC-LEV-04 [P1][U] 在 UOW 外發布 → `ErrQueueRequired`。

#### events/distributed（DEV）（A16、A51、EVT-009）
- UC-DEV-01 [P0][U] `NewEnvelope` 從 ctx 帶入 tenant、scope、correlation、causation、traceparent；Encode/Decode 來回完全一致。
- UC-DEV-02 [P0][U] 未知 schema 版本 → `ErrSchemaUnsupported`；新增 optional 欄位仍相容。
- UC-DEV-03 [P1][U] envelope 內偽造的 producer 或 tenant 不被信任。

#### events/outbox（OBX）（A11、A50、A52、A63）
- UC-OBX-01 [P0][I:S P M] 在可寫 root 中發布 → Outbox 與業務一起提交；回滾 → 都不存在。
- UC-OBX-02 [P0][I:S] 沒有 UOW 或唯讀時發布 → `ErrUnavailable`，Broker 沒有收到任何訊息。
- UC-OBX-03 [P0][I:S P M] 兩個 Worker 用 barrier 同時認領 → 不重疊；舊 lease token 回寫影響 0 列 → `ErrLeaseLost`。
- UC-OBX-04 [P0][I:S P M] Broker 失敗 → 有界退避重試 → 達上限後 dead；dead 可以重送。
- UC-OBX-05 [P0][I:S] Broker nack、unroutable 或逾時 → 不標 sent。
- UC-OBX-06 [P1][I:S P] 有界容量滿 → `ErrCapacity`，業務交易明確失敗。
- UC-OBX-07 [P1][I:S P M] 保留期清理只刪終態資料。

#### events/inbox（IBX）（A06、A53、A54、A79）
- UC-IBX-01 [P0][I:S P M] 合法事件先持久化再 ACK；DB 掛掉 → 不 ACK。
- UC-IBX-02 [P0][I:S P M] 同內容重複 → ACK；同 ID 不同內容 → `ErrContentConflict` 並隔離，原事件不被覆寫。
- UC-IBX-03 [P0][I:S P M] Worker 持有行鎖、在同一交易處理；Commit 前崩潰後重處理 → 業務效果只有一次。
- UC-IBX-04 [P0][U] Verify 拒絕不受信任的 producer。
- UC-IBX-05 [P1][U] `ExternalKey` 對同一個事件和 operation 穩定，可作為外部冪等鍵。
- UC-IBX-06 [P0][I:S] 消費時以服務身分重新授權 scope；已撤權或未知的 scope → 隔離。

#### events/database＋events/postgres（EVS）
- UC-EVS-01 [P0][I:S P M] 同一份 Outbox／Inbox 契約套件分別跑在 `events/database` 和 `events/postgres` 上，結果相同。
- UC-EVS-02 [P1][I:P] Maintenance 重送需要 dead 狀態＋授權＋稽核；非 dead → `ErrReplayNotDead`。
- UC-EVS-03 [P1][I:P] `ProvisionQueues` 建立 permit slot；超過上限 → capacity 錯誤；QueueStats 正確。

#### events/nats（NATS）（A52、RT-007）
- UC-NATS-01 [P1][X] stream 已持久化才算發布成功；stream 不存在 → 錯誤。
- UC-NATS-02 [P1][X] `ConnectLive` 讓兩個訂閱者各自收到（fan-out）。
- UC-NATS-03 [P2][X] Broker 重啟後重送沿用原 ID。

### 2.8 platform

#### platform/audit（AUD）（A62、AUD-001）
- UC-AUD-01 [P0][I:S P M] 業務成功時，必要稽核在同一交易提交；稽核寫入失敗 → 業務回滾。
- UC-AUD-02 [P0][I:S] 被拒或失敗的操作仍寫入獨立安全日誌（不受回滾影響），且內容已遮罩。
- UC-AUD-03 [P0][I:S P M] 8 個併發 Record 後 hash chain 驗證通過；竄改一列 → `ErrTampered` 並指出 seq。
- UC-AUD-04 [P1][I:S P M] `ArchiveBefore` 歸檔到 sink 後，chain 仍連續可驗。
- UC-AUD-05 [P0][H] 查詢／匯出 API：需要 `audit.records.read`；tenant 隔離；分頁與 filter 正確。
- UC-AUD-06 [P1][U] token、password 欄位一律遮罩。

#### platform/blob（BLB）
- UC-BLB-01 [P0][I:S P M] UOW 內 Stage → Commit → 可見；業務回滾 → 不可見，之後被 GC。
- UC-BLB-02 [P0][I:S] 配額：committed＋staged＋新檔 > 上限 → 拒絕；剛好等於上限 → 允許。
- UC-BLB-03 [P0][I:S] 串流中途超過 `MaxObjectBytes` → 拒絕，不留實體檔。
- UC-BLB-04 [P0][I:S P M] tenant B 用 ID 讀不到 tenant A 的物件。
- UC-BLB-05 [P1][I:S] `CollectOrphans` 清掉過期的 staged 與 deleting 物件，用量隨之更新。
- UC-BLB-06 [P0][U] local provider 的檔名含路徑穿越 → 拒絕。
- UC-BLB-07 [P1][I:S] 記錄的 SHA-256 和內容一致。
- UC-BLB-08 [P2][X] S3 sub-module 對 S3 相容端點跑同一份契約。

#### platform/cache（CCH）（A65、A80）
- UC-CCH-01 [P0][U] key 包含 app、version、tenant、完整 scope；兩個 tenant 的相同 resource ID 不會撞 key。
- UC-CCH-02 [P0][U] 16 個併發 `Load` → loader 只跑一次。
- UC-CCH-03 [P1][U] 容量上限生效，淘汰有界。
- UC-CCH-04 [P0][U] 失效通知會發布；publisher 失敗時明確回報；版本遞增後舊資料失效。
- UC-CCH-05 [P1][U] EphemeralStore 原子「取一次」；TTL 到期後消失。
- UC-CCH-06 [P2][X] Redis sub-module 跑同一份契約。

#### platform/definitions（DEF）
- UC-DEF-01 [P1][I:S P M] 兩個服務各自發布定義，composite reader 能合併；不同服務對同一個 key 發布衝突 → 錯誤。
- UC-DEF-02 [P1][I:S] 同版本重發是冪等的；新版本會取代舊版。

#### platform/features（FEA）
- UC-FEA-01 [P0][I:S P M] boolean 與 numeric feature；tenant 覆寫；方案（edition）值。
- UC-FEA-02 [P0][U] `Ceiling: true` 時，tenant 覆寫超過方案上限會被夾限。
- UC-FEA-03 [P0][H] `RequireFeatureMiddleware`：feature 關閉 → 依契約回應，handler 未被呼叫。
- UC-FEA-04 [P1][H] editions 管理 HTTP 需要權限，tenant 隔離。

#### platform/i18n（I18N）
- UC-I18N-01 [P1][U] fallback chain：`zh-Hant-TW` → `zh-Hant` → 預設語系。
- UC-I18N-02 [P1][U] VFS 模組疊層覆寫翻譯。
- UC-I18N-03 [P0][H] Middleware 依 Accept-Language 的 q 值協商；不支援的語系 → 預設。
- UC-I18N-04 [P1][I:S P M] tenant 覆寫（DB）優先於檔案，且 tenant 隔離。
- UC-I18N-05 [P1][U] tenant 時區；非法 IANA 名稱 → 拒絕。

#### platform/jobs（JOB）（A64、JOB-001）
- UC-JOB-01 [P0][I:S P M] 在業務交易中 enqueue；交易回滾 → 沒有 job。
- UC-JOB-02 [P0][I:S P M] Worker 執行前透過 bind 重新授權；payload 被竄改成其他 tenant → 拒絕。
- UC-JOB-03 [P0][I:S P M] 有界退避重試 → dead；手動重送留下稽核。
- UC-JOB-04 [P0][I:S P M] 租約過期後由另一個 Worker 接手；舊 token 的 Finish 影響 0 列。
- UC-JOB-05 [P0][I:S P M] 執行中要求取消 → Finish 狀態為 cancelled，`finished_at` 是正確的時間型別（三庫）。
- UC-JOB-06 [P1][U] payload 超過 maxBytes → 拒絕。
- UC-JOB-07 [P0][U] Cron：5 欄位解析；tenant 時區的 DST 前進與後退；misfire 的 skip／fire-once 行為。
- UC-JOB-08 [P0][I:S] 兩個 CronScheduler 透過 leader lock，同一個 tick 只 enqueue 一次。
- UC-JOB-09 [P1][I:S] Worker 正常停機：停止認領，執行中的 job 跑完。
- UC-JOB-10 [P1][I:P] PG 有界佇列未 provision → `ErrCapacityUnprovisioned`。

#### platform/lock（LCK）
- UC-LCK-01 [P0][U] 互斥取得；第二個取得失敗或等待；釋放後可取得。
- UC-LCK-02 [P0][U] TTL 到期；fencing token 單調遞增；舊持有者的 token 被下游拒絕。
- UC-LCK-03 [P1][U] AutoRenew 讓租約持續；續約失敗時透過 lost channel 通知。
- UC-LCK-04 [P1][U] `AcquireWait` 受 ctx 期限約束。
- UC-LCK-05 [P0][I:P] PG advisory lock 跨兩條連線互斥；key prefix 隔離；非法 key 被拒。

#### platform/ratelimit（RL）
- UC-RL-01 [P0][H] 依 global／tenant／user／IP／endpoint 各維度的 fixed window；超量 → 429＋Retry-After。
- UC-RL-02 [P0][U] 50 個併發請求、上限 10 → 恰好 10 個通過。
- UC-RL-03 [P1][U] 日曆視窗依 tenant 時區切換。
- UC-RL-04 [P0][U] store 故障時 FailClosed 會拒絕、FailOpen 會放行，且呼叫 error hook。
- UC-RL-05 [P0][U] 登入節流：帳號、IP、組合三個維度；退避延遲；成功後重置；帳號以雜湊保存。

#### platform/sequence（SEQ）
- UC-SEQ-01 [P0][I:S P M] `Next` 依 tenant 和 key 單調遞增；tenant 隔離；key 大小寫敏感。
- UC-SEQ-02 [P0][I:S P M] 業務交易回滾時號碼一起回滾。
- UC-SEQ-03 [P0][I:S P M] 16 個併發 `NextBatch` → 區間互不重疊，聯集連續。
- UC-SEQ-04 [P0][I:S P M] 到達 int64 上限 → `ErrOverflow`（三庫行為一致）。
- UC-SEQ-05 [P0][I:S] `CodeGenerator` 的 `M-{yyyy}-{seq:4}` 在 tenant 時區跨年時重置；Widen 與 Reject 溢位策略。
- UC-SEQ-06 [P1][I:S] `NextBatchHost`；batch 大於 `MaxBatchSize` → 拒絕。

#### platform/settings（SET）（A65、A80）
- UC-SET-01 [P0][I:S P M] 分層優先序 Resolve 正確；`Inspect` 列出完整解析鏈。
- UC-SET-02 [P0][U] 鎖定的組態鍵不能被 tenant 覆寫。
- UC-SET-03 [P0][I:S P M] 加密設定在 DB 中是密文，讀取時解密，`Inspect` 顯示 `[REDACTED]`。
- UC-SET-04 [P1][U] 快取通知失敗會明確回報；TTL 到期後收斂。
- UC-SET-05 [P0][I:S] tenant 與 org 隔離；繼承順序依規範（A80）。
- UC-SET-06 [P0][H] HTTP 讀取需要 settings.read、寫入需要 manage；回應中的 secret 已遮罩。
- UC-SET-07 [P1][U] 定義驗證：型別或允許值不符 → 拒絕。

#### platform/statemachine（SM）
- UC-SM-01 [P0][I:S P M] 合法轉換更新狀態，history 在同一交易寫入。
- UC-SM-02 [P0][U] 目前狀態不允許的 trigger → `TransitionError`。
- UC-SM-03 [P0][U] Guard 失敗 → 回傳 GuardFailure 的 code 和 reason，狀態不變。
- UC-SM-04 [P0][U] `RequirePermission` 不通過 → 拒絕。
- UC-SM-05 [P0][I:S] Action 回錯 → 回滾，沒有 history 也沒有事件。
- UC-SM-06 [P1][I:S] 發出 `StateChangedEvent` Local Event。
- UC-SM-07 [P1][U] 建構時圖形非法 → `ErrInvalidGraph`。
- UC-SM-08 [P1][I:S P M] history 分頁查詢且 tenant 隔離。

### 2.9 transport

#### transport/http（HTTP）（A14、A48、A49）
- UC-HTTP-01 [P0][H] CommandEndpoint 的順序：驗證失敗 → 401 且不解碼；tenant 失敗；沒權限 → 403；body 太大 → 413；驗證錯誤 → 400 problem+json；成功時 2xx 在 Commit 之後才寫出。
- UC-HTTP-02 [P0][H] Commit 失敗、確定回滾、Commit Unknown → 一律不會出現 2xx；Unknown 有可辨識的錯誤碼。
- UC-HTTP-03 [P0][H] QueryEndpoint 一律唯讀。
- UC-HTTP-04 [P0][H] Idempotency header：必填時缺少 → 400；重送 → 回傳原結果。
- UC-HTTP-05 [P0][H] problem+json 不含 DSN、SQL、stack trace。
- UC-HTTP-06 [P1][H] `StreamOperation` 每次操作是獨立的短 scope，串流期間沒有長交易。
- UC-HTTP-07 [P1][H] VersionedRouter：版本群組、Deprecation／Sunset／Link header、未知版本。
- UC-HTTP-08 [P1][U] 從真實路由產生的 OpenAPI 3.1 文件合法。
- UC-HTTP-09 [P1][H] SecurityHeaders 預設值（CSP 等）。
- UC-HTTP-10 [P0][H] ClientResolver：只信任受信 proxy 的 X-Forwarded-For；未受信來源偽造的 XFF 被忽略。
- UC-HTTP-11 [P1][H] SPAHandler：深層連結回 index、靜態資源正常、路徑穿越被擋。
- UC-HTTP-12 [P0][H] Bearer 和 Cookie 同時出現 → AMBIGUOUS_CREDENTIAL。
- UC-HTTP-13 [P1][H] `WithTimeout` 會取消 handler 的 ctx。

#### transport/http/propagation（PROP）
- UC-PROP-01 [P0][H] 服務 A 簽章、服務 B 驗證 → 還原 tenant 與 principal。
- UC-PROP-02 [P0][H] 過期、超過 clock skew、竄改、caller 不在允許清單、purpose 不同 → 拒絕。
- UC-PROP-03 [P1][H] AuthorityValidator 拒絕已撤銷的身分。

### 2.10 observability（OBS）（A66）
- UC-OBS-01 [P1][U] span 帶 operation ID；traceparent 傳遞後可 `Restore`。
- UC-OBS-02 [P0][U] log 遮罩 token 和 secret。
- UC-OBS-03 [P0][U] metrics label 有界，不含 tenant／scope／principal ID。
- UC-OBS-04 [P0][H] 必要依賴掛掉 → readyz 失敗；只有可選 Broker 掛掉 → readyz 仍正常；livez 不受影響。

### 2.11 認證模組

#### modules/identity（ACC）
- UC-ACC-01 [P0][I:S P M] 註冊帳號（per-tenant 唯一）：同 tenant 重名 → 拒絕；其他 tenant 同名 → 允許；global 模式下跨 tenant 也拒絕。
- UC-ACC-02 [P0][I:S] 用密碼登入 → 取得短效 JWT＋refresh；密碼錯誤回通用錯誤，不洩漏帳號是否存在。
- UC-ACC-03 [P0][I:S P M] refresh 輪替；重用舊 refresh → 偵測到重放並撤銷整個 token family。
- UC-ACC-04 [P0][U] TOTP 綁定與驗證；同一個 step 重用 → 拒絕；recovery code 只能用一次。
- UC-ACC-05 [P0][I:S] 登出撤銷 session，之後用該 session 存取 → 拒絕。
- UC-ACC-06 [P0][I:S] 帳號停用或鎖定 → 登入被拒；產生 SecurityEvent。
- UC-ACC-07 [P0][H] `idhttp.NewHandler` 端點端到端：註冊、登入、refresh、登出、TOTP。

#### modules/identity/oidc（sub-module，OIDC）
- UC-OIDC-01 [P1][H] 登入時的 state、nonce、PKCE 正確；callback 帶合法 code → 已綁定帳號登入成功（使用 `internal/testkit/idp`）。
- UC-OIDC-02 [P1][H] state 不符、nonce 重放、code 過期 → 拒絕。
- UC-OIDC-03 [P0][H] 未綁定的外部身分**不會因為 email 相同而自動合併**；建立或綁定都需要明確的已驗證動作。

#### modules/apikey（AK）
- UC-AK-01 [P0][I:S P M] 建立 key 的權限不能超過建立者（天花板）；超過 → 拒絕。
- UC-AK-02 [P0][I:S] 原始 key 只回傳一次，DB 只存雜湊。
- UC-AK-03 [P0][H] 透過 pipeline 驗證後，principal kind 為 apikey，權限受 key 的範圍限制。
- UC-AK-04 [P0][I:S] 輪替時舊 key 在寬限期內有效、之後失效；撤銷立即生效；過期 key 被拒。
- UC-AK-05 [P1][I:S] tenant 隔離；即將到期 key 的提醒清單。
- UC-AK-06 [P1][I:S P M] 各租戶透過 `platform/settings`（`apikeys.prefix`、`apikeys.secret_length`）獨立決定 API Key 前綴與長度、零停機輪換切換新規則，並阻擋 `LayerUser` 覆寫及越界值。

#### modules/deviceauth（DVA）
- UC-DVA-01 [P0][I:S P M] 裝置開始註冊 → 使用者在瀏覽器輸入確認碼核准 → 裝置啟用。
- UC-DVA-02 [P0][I:S] 確認碼錯誤或過期 → 拒絕；暴力嘗試有上限。
- UC-DVA-03 [P0][H] 簽章 HTTP 請求驗證通過；重放（相同 timestamp 與內容）→ 拒絕；超過 clock skew → 拒絕。
- UC-DVA-04 [P1][I:S] 金鑰輪替需要雙重證明。
- UC-DVA-05 [P0][I:S] 撤銷裝置後，請求被拒。

### 2.12 業務模組

#### modules/objecttags（TAG）
- UC-TAG-01 [P0][I:S P M] 標籤名稱正規化後在 tenant 內唯一（大小寫不敏感）。
- UC-TAG-02 [P0][I:S P M] `AssignTags`：VisibleFilter 拒絕的物件 → 不能指派，也不會出現在清單中。
- UC-TAG-03 [P0][I:S P M] `BatchTagsForObjects` 一次取回整頁物件的標籤，結果正確。
- UC-TAG-04 [P0][I:S P M] `Search` MatchAny／MatchAll；`PredicateSQL` 嵌入業務查詢在三庫都可用；`%`、`_` 萬用字元被跳脫。
- UC-TAG-05 [P1][I:S] 刪除標籤前的 ImpactReport；刪除後指派一併移除。
- UC-TAG-06 [P1][I:S] `PurgeOrphans` 清掉已刪除物件的指派。
- UC-TAG-07 [P0][H] HTTP 端點需要 view／manage 權限，tenant 隔離。
- UC-TAG-08 [P0][I:S] sharelink 橋接：訪客只看得到被分享資源的標籤；其他資源或不允許的動作 → 拒絕。

#### modules/objectversioning（VER）
- UC-VER-01 [P0][I:S P M] Commit 產生 v1；內容相同只是 key 順序不同 → created=false，不產生新版本。
- UC-VER-02 [P0][I:S P M] Publish 移動 label；`GetAsOf` 依生效時間查到正確版本。
- UC-VER-03 [P0][U] RFC 6902 Diff 依 CollectionKey 對齊。
- UC-VER-04 [P0][I:S] Restore 舊版會產生新版本；`Reconcile` 計畫正確分出新增／更新／刪除。
- UC-VER-05 [P0][I:S P M] Prune（KeepLast、Tiered）絕不刪除最新版、有 label 的版本、被 pin 的版本和未來生效的版本。
- UC-VER-06 [P1][I:S] 每個被修剪的版本都呼叫一次 OnPrunedHook；hook 回錯時依契約處理。
- UC-VER-07 [P0][I:S P M] 同一個物件 8 個併發 Commit → 版本號線性、不重複。
- UC-VER-08 [P0][I:S P M] owner（tenant／scope）隔離。
- UC-VER-09 [P1][I:S] Blob 橋接：覆寫檔案時保留歷史版本；修剪後實體 blob 與配額被釋放。
- UC-VER-10 [P1][H] HTTP 端點（含 pin 路由）。

#### modules/processmanager（PM）
- UC-PM-01 [P0][I:S P M] `HandleInboxEvent` 依 correlation 建立實例、推進狀態，同一交易寫入 Outbox 指令。
- UC-PM-02 [P0][I:S] 重複事件是冪等的。
- UC-PM-03 [P0][I:S P M] 排程逾時帶 token：目前 token 的 `HandleTimeout` → 觸發補償；過期 token → no-op（回傳 false）。
- UC-PM-04 [P0][I:S] 步驟失敗 → 以逆序執行補償。
- UC-PM-05 [P1][U] Correlator 回錯 → 拒絕。
- UC-PM-06 [P0][I:S P M] 不同 tenant 使用相同 correlation ID → 互不影響。
- UC-PM-07 [P1][I:S] 逾時與真實的 `jobs/database.Store` 整合。

#### modules/serialnumber（SN）
- UC-SN-01 [P0][I:S P M] 管理者透過 tenant 層設定定義發號機（literal、date、field、disk 片段）→ `Next` 回傳例如 `SO-2026-A0001`。
- UC-SN-02 [P0][U] 混合進位里程表在多個符號盤間正確進位（含分隔字元）。
- UC-SN-03 [P0][U] 溢位層切換；兩層輸出可能撞號 → 編譯時就被拒絕。
- UC-SN-04 [P0][I:S] 線上追加溢位層不重設計數器；結構變更會換 CounterKey。
- UC-SN-05 [P0][I:S] 日期片段在 tenant 時區的期間邊界重置。
- UC-SN-06 [P1][I:S] 使用率跨越門檻時，同交易只發出一次 `CapacityWarningEvent`。
- UC-SN-07 [P0][H] `/serial-numbers/validate` 對非法定義（自訂符號有歧義、日期階層非法）回傳 ValidationReport。
- UC-SN-08 [P0][I:S P M] 16 個併發 `Next` → 全部唯一。
- UC-SN-09 [P0][H] tenant 覆寫 vs host 全域發號機；管理全域需要 `PermissionManageGlobal`。
- UC-SN-10 [P1][H] catalog 與來源值分頁；分頁參數溢位被擋。
- UC-SN-11 [P1][U] `Start` 起始值回溯解析。

#### modules/sharelink（SHR）
- UC-SHR-01 [P0][I:S P M] Create 只回傳一次原始 token，DB 只存雜湊。
- UC-SHR-02 [P0][I:S] 允許的動作 → 通過；未允許的動作 → 拒絕。
- UC-SHR-03 [P0][I:S P M] `MaxUses=5` 時 20 個併發使用 → 恰好 5 個成功。
- UC-SHR-04 [P0][I:S] TTL 到期失效；Revoke 立即生效。
- UC-SHR-05 [P0][I:S] `AllowAnonymous=false` 時需要登入。
- UC-SHR-06 [P1][I:S] 使用與拒絕都寫入 AuditSink。
- UC-SHR-07 [P0][H] owner scope 隔離；HTTP 權限。

#### modules/webhook（WH）
- UC-WH-01 [P0][I:S P M] 訂閱已註冊的事件；未註冊事件 → 拒絕；URL 驗證（不允許 http、不允許私網 IP）。
- UC-WH-02 [P0][I:S P M] Publish 只為同 tenant 的相符訂閱建立 delivery；`DeliverDue` 帶 Standard Webhooks header 送出；收端 `VerifySignature` 驗證通過。
- UC-WH-03 [P0][I:S] RotateSecret：寬限期內同時帶新舊兩組簽章；寬限期後只有新簽章。
- UC-WH-04 [P0][I:S] 失敗時指數退避；連續失敗達門檻 → 熔斷停用訂閱。
- UC-WH-05 [P0][U] SSRF：DNS 解析到 127.0.0.1、169.254.169.254、RFC1918 → 撥號時被擋；不跟隨重導向。
- UC-WH-06 [P0][I:S P M] 訂閱 secret 以 keyring 加密保存。
- UC-WH-07 [P0][I:S P M] 兩個 dispatcher 併發 → 不重複投遞（租約）。
- UC-WH-08 [P1][I:S] `PruneExpiredDeliveries`。
- UC-WH-09 [P1][U] OpenAPI webhooks 區段匯出。
- UC-WH-10 [P0][H] 管理 HTTP 權限；跨 scope 隔離。

#### modules/workflow（WF）
- UC-WF-01 [P0][I:S P M] Start 後循序執行 Step → completed。
- UC-WF-02 [P0][I:S] Branch 依條件走對分支。
- UC-WF-03 [P0][I:S P M] WaitForEvent 持久化暫停；收到事件後繼續；其他 tenant 的同名事件被忽略。
- UC-WF-04 [P0][I:S] WaitUntil 以 clock 推進喚醒。
- UC-WF-05 [P1][I:S] StepBack 退回一步。
- UC-WF-06 [P0][I:S] Step 失敗依 retry policy 重試 → 逆序補償 → failed。
- UC-WF-07 [P0][I:S P M] Suspend／Resume 閘門；在非法狀態 Resume → conflict。
- UC-WF-08 [P0][I:P M] 兩個 engine 同時 StepOnce → 只有一個推進（lock＋版本）。
- UC-WF-09 [P0][I:S] tenant 停用 → 延後執行（deferral），不越權執行。
- UC-WF-10 [P1][I:S] 步驟內透過 Outbox 發布事件，和步驟同交易。
- UC-WF-11 [P1][I:S] 新建 engine 實例後，能從持久化狀態（`pangolin/v1`）繼續。

#### modules/realtime＋signalr＋jetstream（RTM）（A96–A104）
- UC-RTM-01 [P0][X] 官方 `@microsoft/signalr` client 協商並連線；token 只能用一次；Origin 不在允許清單 → 拒絕（A96）。
- UC-RTM-02 [P0][X] Invoke 取得 Completion；畸形 frame、超大訊息、未知方法 → 安全拒絕（A97）。
- UC-RTM-03 [P0][X] 依 tenant、scope、principal 精確配送；同一使用者多裝置；不同 tenant 的同 ID 不混用（A98）。
- UC-RTM-04 [P0][X] 排入佇列後、寫入前撤權 → 不會送達；重連不能恢復已失效的訂閱（A99）。
- UC-RTM-05 [P0][I:S] 透過 Outbox 發布：提交 → 送達；回滾 → 不送達（A101）。
- UC-RTM-06 [P1][X] 兩個節點經 JetStream，各自的 client 都收到；控制組收不到（A102）。
- UC-RTM-07 [P1][X] 慢 client 被移除，其他連線照常；Drain 有界（A103）。

### 2.13 CLI 與 scaffold（CLI）（A67、A94）
- UC-CLI-01 [P0][C] `pangolin new`（tenant-only）→ 產生的專案在乾淨目錄 `go build`、`go test` 通過。
- UC-CLI-02 [P0][C] organization profile → 完整模組與 migration 都在，沒有半套。
- UC-CLI-03 [P0][C] 目標目錄已存在 → 非零退出，既有檔案沒有被覆寫。
- UC-CLI-04 [P1][C] `module add`（例如 realtime）→ 產物可以建置。
- UC-CLI-05 [P1][C] `migrate`／`doctor` 對 SQLite 執行，回報正確。
- UC-CLI-06 [P1][C] `openapi` 匯出合法；`upgrade` dry-run 產生計畫但不改檔。
- UC-CLI-07 [P0][C] `--help`；未知旗標 → 非零退出。
- UC-CLI-08 [P2][C] `seed` 指令。

---

## 3. 跨模組旅程（JRN）——補實際應用覆蓋的核心，全部 P0

每個旅程都是一個測試檔，以真實組裝（`app`／`runtime`＋真實 DB＋HTTP）從頭跑到尾，每一步都要斷言，最後用 Observer 盤點 DB 的終態。

| ID | 旅程 | 涵蓋模組 | 引擎 |
|---|---|---|---|
| JRN-01 | **SaaS 開通**：Host 建立 tenant → 註冊管理員帳號 → TOTP 登入 → 建 enterprise／org → 邀請成員 → 成員以 org scope 建資源 → 稽核 chain 驗證通過 | tenancy、identity、organization、policy、audit、uow | S P M |
| JRN-02 | **訂單生命週期**：HTTP 冪等建單 → serialnumber 編號 → statemachine 帶 guard 與權限轉換 → Outbox 整合事件 → 「服務 B」Inbox 消費 → processmanager saga 逾時補償 → webhook 送到外部收端並驗簽 | transport、idempotency、serialnumber、statemachine、outbox、inbox、processmanager、jobs、webhook | S P M |
| JRN-03 | **文件協作**：blob Stage／Commit → 覆寫時 objectversioning 留版 → 貼標籤 → 對訪客發 sharelink → 訪客經橋接看到標籤 → 撤銷 → 拒絕 | blob、objectversioning、objecttags、sharelink、橋接 | S P M |
| JRN-04 | **撤權一致性**：成員訂閱 realtime、有快取設定和冪等紀錄 → 撤銷 membership → realtime 不再送達、API 403、快取不外洩、冪等重播被拒 | organization、realtime、cache、settings、idempotency | S（RTM 部分 X） |
| JRN-05 | **設定驅動跨庫部署**：同一個 Bookstore 類迷你應用，只換 `database.driver` 跑完整寫讀流程，三庫的業務結果逐欄比對一致 | database、uow、seed、migration | S P M |
| JRN-06 | **運維**：Broker 離線 → Outbox 積壓有界 → 恢復 → 排空；請求進行中送出停機 → 正確 Drain | outbox、runtime、observability | S P |
| JRN-07 | **CLI／裝置客戶端**：裝置登入 → 簽章呼叫 API → 為 CI 建 API key → 觸發限流 → 撤銷 → 拒絕 | deviceauth、apikey、ratelimit、identity | S |
| JRN-08 | **Per-tenant DB**：把 tenant 移到獨立 DB → 該 tenant 的 job 和 workflow 照常運作，其他 tenant 不受影響 | tenantdb、jobs、workflow | S P |
| JRN-09 | **簽核流程**：workflow WaitForEvent 等待核准 → 依 tenant 語系與時區產生通知文字 → cron 提醒 job | workflow、i18n、jobs、settings | S |
| JRN-EXT-01 | **Drone-CI 風格動態 Git 專案授權**：角色模板 (`4980001`) → `externalcred` PKCE 無 `id_token` 綁定 (`4980002`–`4980003`) → `RouteScopeResolver` + `scope/external` 單次預取進 ReadWrite UOW → 模板關閉即時 403 → 本地 `User Deny` 壓過 `git.admin` → Creator-bound API key 隨外部撤權失效 → Git 斷線 503 → `modules/decisions/policy` `RestrictOnly` 維護時段與 `Undetermined` fail-closed | policy、scope/external、externalcred、decisions/policy、identity、transport | S |

#### security/scope/external、policy 模板、externalcred、decisions/policy（EXT，ADR28）
- UC-EXT-01 [P0][U] `RoleResolver` + `RoleTemplateStore` 動態角色轉細粒度權限與 `EffectivePermissions`（單次請求 1 次外部查詢）。
- UC-EXT-02 [P0][U] 外部 `Allow` 無法覆寫本地 `User`/`Tenant`/`System` Deny 與父權限 Deny。
- UC-EXT-03 [P0][U] `CustomAuthorizeEscapeHatch` 必填 `Reason`、啟動警告，且執行期仍遭 `CheckDelegation` 與 `Restrictions` 攔截。
- UC-EXT-04 [P0][U] 外部 `5xx`／逾時回 `503 SCOPE_AUTHORITY_UNAVAILABLE`，過期 L2 快取絕不回退。
- UC-EXT-05 [P0][U] 外部 `401`／`403`／`404` 統一收斂 `403 PERMISSION_DENIED`（防存在性探測）。
- UC-EXT-06 [P0][U] `FreshnessWithinWindow` 防 ReadWrite UOW 雙打外部 API、唯讀與可寫交易內禁止重新取得外部快照。
- UC-EXT-07 [P0][I:S] `4980001` `RoleTemplateStore` 三層覆寫（實例 > 租戶模板 > 系統模板）與 `tenant` Scope `targetScopeKind` 校驗。
- UC-EXT-08 [P0][U] Creator-bound API Key 隨外部撤權立即失效（經 `MembershipChecker`）。
- UC-EXT-09 [P0][I:S] `4980002`–`4980003` `modules/externalcred` 加密 AAD 隔離、JSON 脫敏與 `RevokeAccountTokensHook`。
- UC-EXT-10 [P0][U] 16 goroutine 併發 `AcquireAccessToken` 旋轉式 refresh 僅換發 1 次且全員成功。
- UC-EXT-11 [P0][U] `modules/decisions/policy` `RestrictOnly` 抑制 allow 且 `Undetermined` fail-closed。
- UC-EXT-12 [P0][U] `archguard.CheckAuthzDesign` 非阻斷輸出 `[ADVISORY]`，不進入 blocking Violation。

---

## 4. 完成判定

1. P0 的 UC 和 JRN 全部有對應測試（pass、fail 或 api-gap），manifest 沒有遺漏。
2. 綠燈的 UC 在 `go test -race -count=3 ./tests/usecases/...`（SQLite）下穩定。
3. 三庫模式下的結果記錄在 manifest（P／M 欄）。
4. 每個紅燈都有 `defects.md` 條目，附重現指令和失敗輸出。
5. 沒有任何 production 檔案的 diff（`git diff --stat bac63c0 -- ':!tests/usecases' ':!**/*_uc_test.go'` 必須是空的）。
