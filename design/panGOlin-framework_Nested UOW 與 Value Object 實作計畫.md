# panGOlin-framework｜Nested UOW 與 Value Object 實作計畫

**狀態為 Planned。** 依據 `0.9.0-dev`、commit `1cad79bd0de09f10e4bf6a57904abd549f05d2b3`。本文整合已確認的設計與隔離原型證據，供實作審查。正式規範、公開 API、版本、里程碑進度與驗收狀態均維持原樣。

**設計範圍已收斂為 D01–D17。** §9 保留 V01–V16 群組，逐項列出修正後的驗收案例。§11 分列現版對照、原型反例與修正結果。SQL Adapter 取消登記競態歸入 D14。正式交付仍待後續授權及同版本驗收。

**交付目標**是在同一筆可寫交易中，讓應用服務能撤銷一段可選工作，連同該段的事件、受管狀態和成功回呼一起撤銷。框架若無法保證局部復原，必須立即告知呼叫端整筆交易已不能提交。最終回應再區分確認回滾與結果不明。

| 閱讀目的 | 章節 |
|---|---|
| 確認範圍與決策 | [1. 使用情境與決策](#decisions)、[2. 正式契約差異](#contracts) |
| 審查交易設計 | [3. 傳播與准入](#admission)、[4. 分支完成與資源](#branches)、[5. 通知及回呼](#outcomes) |
| 審查 Domain 與配送 | [6. Value Object](#values)、[7. 事件與版本](#events) |
| 查核六項修正 | [決策與驗收對照](#verification-d12)、[整合驗證紀錄](#integrated-evidence) |
| 拆分工作、驗收與升級 | [8. 工作包](#work)、[9. 驗收矩陣](#acceptance)、[10. 相容與上線](#release)、[11. 證據](#evidence) |

<a id="decisions"></a>

## 1. 使用情境與決策

以訂單套用可選優惠為例。外層建立訂單，Nested 內保留優惠、寫入明細、排入事件及登記回呼。優惠過期時，應用服務必須辨識局部復原結果，才能選擇以原價繼續。若優惠在此業務是必要條件，仍可直接將錯誤傳出，讓整筆交易中止。

| 路徑 | 應用服務可做的事 | 可觀察結果 |
|---|---|---|
| 優惠成功，外層成功 | 於外層完成後回傳成功 | 訂單、優惠與 Outbox 同次提交 |
| 優惠已確認局部回滾 | 捕捉指定業務錯誤，繼續處理運費 | 只保留訂單與運費。優惠的失敗及清理回呼各一次 |
| 優惠已合併，外層後來失敗 | 回傳整筆失敗 | 已合併工作跟隨外層，沒有成功回呼 |
| 儲存點失效或交易遭資料庫中止 | 停止同根工作，回傳錯誤 | 當下辨識根已受阻。根清理後才有最終結果 |
| Commit 回應遺失 | 以原冪等鍵查詢與對帳 | 回報 Unknown，禁止自動重跑或承諾資料不存在 |
| 獨立 RequiresNew 的提交確認遺失，錯誤傳出父 callback | 依子操作原鍵對帳，禁止無條件重試整筆命令 | 即使父已回滾，仍顯示子 OperationID 與 Unknown |

### 1.1 已確認的十七項決策

D01–D17 只供本計畫追蹤，不占用正式需求 ID。下列語意均已確認。具體 Go 名稱、欄位拼法、設定鍵及產生工具入口仍為提案，除非已有明示契約。

| 編號 | 已確認語意 | 驗收位置 |
|---|---|---|
| D01 | Required 一般業務失敗標記最近的 Nested，沒有 Nested 時標記根 | V01、V02 |
| D02 | Active 中的 `SetRollbackOnly` 作用於最近邊界，另提供明確的強制根回滾入口 | V02、V05 |
| D03 | 根進入 rollback-only 後拒絕同一情境的新 Required、Nested、RequiresNew，保留已獨立提交的結果 | V03、V04 |
| D04 | 父層結束時仍有未完成的同交易子工作，整筆中止並收回已登記回呼 | V06、V07 |
| D05 | Set、Dict 使用完整語意鍵，支援含集合、不能用 Go 原生比較的 VO | V11 |
| D06 | 明示對外欄位，產生版本化 Codec，保留手寫投影與轉換 | V12、V13 |
| D07 | 外部強制根回滾要求必須回報是否被接受。完成中回 Busy，結束後回 Closed | V05 |
| D08 | RequiresNew 取得資源後、callback 前再次檢查父層。已進入 callback 的獨立根維持獨立性 | V04 |
| D09 | 預設 `MaxNestedDepth=8`、`MaxNestedCount=128`，分開限制，超限只拒絕該次進入 | V08 |
| D10 | 編碼時驗證目標版本可重建，含降版造成的鍵碰撞 | V12 |
| D11 | 提交前以最終 Envelope 與實際 Broker 標頭檢查已配置的配送限制 | V14 |
| D12 | Completing 保留框架受控的同步 Required。逐一封閉 Handler 視圖，接受其內部失敗標記及完成回呼登記，未完成工作阻止提交 | V03、V05–V07、V13、V15–V16 |
| D13 | Go 與 HTTP 分開表達父根及相關獨立交易的結果，未解決的 Unknown 優先回報 | V03–V05、V15–V16 |
| D14 | 以視圖祖先關係限制同交易操作。在 SAVEPOINT 後、安裝前及 Begin 後重驗資格，取消登記與清理同步 | V01、V03–V06、V09 |
| D15 | 區分局部標記、已局部復原與根受阻，所有回呼保留原登記分支的 ScopeID | V02–V03、V05、V07 |
| D16 | 明定可支援的交易操作，阻止隱式提交與手動控制。無法確認交易完整性時回報 Unknown，保留 SQLite writer 保護 | V01、V04–V05、V09、V15 |
| D17 | Codec 嚴格檢查版本與 Unicode。Set 建構保留第一筆，Dict 建構及 Set／Dict 解碼拒絕重複語意鍵 | V10–V13、V16 |

### 1.2 共同架構與範圍

- 採用 Ambient 子容器與泛型受管資源。Manager 管理交易、活動分支、錯誤及回呼。各資源保有私有槽位，框架統一準備候選值、清理和安裝。
- Domain 正式提供非泛型、零狀態、直接嵌入的 `domain.ValueObject`。自動認證型別，預設全部值欄位參與比較，可明示覆寫。私有巢狀欄位以同套件產生碼存取，支援手寫與 ArchGuard。
- Entity 保有身分與可變行為。需要隔離的 Entity 狀態採 B2，由 Domain 投影成不可變 VO。保護一般 Go API 下的意外共享與誤用，不聲稱能防止刻意透過反射或 unsafe 破壞私有內容。
- 不開放手動交易控制、任意儲存點名稱、Suppress、非交易業務寫入、隱式重試或跨 DB 原子提交。不承諾復原任意閉包、所有 ORM 快取、已寄出的郵件或外部服務副作用。可靠副作用仍走 Outbox 與冪等處理。

<a id="contracts"></a>

## 2. 正式契約差異與變更順序

依[實作規範書](panGOlin-framework_實作規範書.md)、[工程品質與防回歸驗證規範](panGOlin-framework_工程品質與防回歸驗證規範.md)、[里程碑規劃書](panGOlin-framework_里程碑規劃書.md)及[架構總覽](panGOlin-framework_完整架構與實作規劃書.md)分工。獲准實作後先更新唯一正式契約，再修改案例和交付映射，最後才改 Runtime。保留既有版本與歷史證據。

| 契約位置 | 需要明定或修訂的內容 |
|---|---|
| §1–§4，含 §3.4 | Domain 依賴界線、VO 型別與相等性、Entity 投影、不可變 Ambient 鏈與分支容器。補充 Command／Query 沿用目前視圖的規則 |
| §5.1–§5.3、UOW-001–013、031–032 | 增列受管 Nested。UOW-006 的共用佇列限定當前分支。UOW-007 的不相容仍阻止根提交。改寫 UOW-008／A22 的最近邊界規則，保留無 Nested 時吞錯仍回滾。修訂 UOW-013／A27，保留拒絕未知值、Suppress 及手動控制 |
| §5.4–§5.7、UOW-014–030 | 明定期限、取消與清理同步、受控完成權限、回呼來源及結果、局部與根標記、獨立交易錯誤歸屬。UOW-020–022 的確定性要求延伸至儲存點失效，保留根一次 Commit |
| §6、§16、EVT-001–009、API-001–003 | Local 快照與 Handler 生命週期、嚴格版本與字串編解碼、大小預檢、Outbox／Inbox、關聯交易的 Problem 回應、串流短操作。維持持久化與路由確認要求 |
| §7–§9、§14.2 | Tenant、Principal、Scope、RLS、單一 DB key、交易式 DML 與部署權限、SQLite 鎖及 Settings 通知、必要 Audit、冪等成功結果及對帳。明確區分失敗安全事件與成功業務稽核 |
| §11–§13、§15–§17 | 設定、產生工具、案例、替代 Provider、交付範圍與受影響選配模組。新需求依現有編號制度追加，不重編既有需求或更動歷史版範圍 |

將交易語意、Domain VO、事件相容性及替代 Provider 取捨寫入 ADR。里程碑只承接新增或變更的交付責任，保留 M2、M3 原版已驗收紀錄。本文工作包不另設正式進度來源。

目前 `tests/verification/test_engineering_gates.py` 的 A27 檢查禁止公開 Savepoint／Suppress 函式及 Scope 手動控制。保留這層防護，另加正向測試證明只有 `Within` 可指定 Nested。同步 `scripts/contract_matrix.py`、`tests/contract/{api,cases,subtests,verification}.json`、三個 profiles 及實際驗收入口，逐項檢查生成差異與證據映射，避免只放寬正規表示式。

<a id="admission"></a>

## 3. 傳播、准入與資料庫能力

### 3.1 公開入口提案

沿用 `UnitOfWorkManager.Within(ctx, options, callback)`，在 `Propagation` 末端新增 `Nested`，保留 Required 的零值及 RequiresNew 數值。更新 `valid` 與明確分派，未知值一律拒絕。一般 Command／Query 仍走 Required，應用服務在需要局部復原之處明示 `Propagation: uow.Nested`，所有內部呼叫使用新 callback context。

下表為首版預定支援面。原型以同一可寫交易執行受控 SQL。產品入口採保守限制，避免無根時隱式新開交易或將無法支援的資源靜默降級。

| 目前狀態 | Required | Nested | RequiresNew |
|---|---|---|---|
| 無有效父操作，且為正常頂層入口 | 依既有政策建立根 | 缺少父層即拒絕，不 Begin | 依既有政策建立獨立根 |
| 活動中的可寫交易 | 共用當前視圖的分支 | 同交易建立子分支，必須具備儲存點能力 | 建立獨立根、交易和槽位 |
| 唯讀視圖或非交易唯讀 | 只可加入相容讀取 | 拒絕，不繞過唯讀限制 | 依既有身分、期限、資源與寫入限制判定 |
| 當前分支已標記局部失敗 | 停止該分支的共用操作 | 禁止繼續向下建立儲存點 | 依根狀態及獨立交易規則判定，不能解除局部標記 |
| 根已標記 rollback-only | 拒絕 | 拒絕 | 拒絕，包含開啟中的第二次檢查 |
| Completing／已關閉 | 完成中僅允許有效受控視圖同步加入 Required，視圖封閉後拒絕 | 拒絕 | 拒絕 |

- Nested 繼承目前有效的可寫交易、隔離級別、已授權 binding、DB key 與剩餘期限。首版限可寫父視圖下的繼承或明示 ReadWrite，TransactionAuto 或相容 Transactional。讀取限縮使用 Required ReadOnly。明示不相容模式、隔離級別、身分、owner 或同根資源衝突按原嚴格契約處理。未知選項、負逾時、nil callback 不執行使用者邏輯。
- 正 Timeout 取父期限、傳入 context 期限與子期限之最早者。取消、逾時、Panic 不走一般局部業務失敗。保留原因，使用獨立且有界的清理 context，Panic 清理後重拋原值。不可用清理 context 續做業務寫入。
- 同根只有一條活動路徑。每個 Required 視圖及 Nested 分支記錄直接父視圖，進出時持生命週期鎖核對存活祖先與目前最內層。允許 Root → Required → Nested，禁止保留前一個 Required 時用舊父 context 另開兄弟 Nested，即使沒有 SQL 重疊。並行誤用回 Busy、阻止根提交，逾期視圖回 Closed。總計數用來偵測未歸還工作，不能單靠計數判斷祖先。
- 父視圖不得在同交易子層活動時重入 SQL、登記回呼或修改受管狀態。辨識未關閉 Rows／BatchResults 及跨視圖 handle。平行資料庫工作沿用獨立 RequiresNew 或重新授權的頂層入口。獨立根不占父交易的活動位置。Detach 不提供恢復原根的能力。

### 3.2 准入、交付 callback 前的重驗與限額

1. 入口先檢查生命週期、可信 binding、目前根的受阻狀態、選項與資源相容性。由父根擁有者判定，不能藉另一個 Manager 略過。
2. Required 在登記加入時、Nested 在保留分支時持鎖重驗。儲存點建立成功後，交付 Nested callback 前再檢查分支歸屬、父資格、根標記、取消及期限。期間若已接受強制根回滾，停止並清理，callback 執行零次。
3. RequiresNew 隔離父槽位並解析資源。Begin 成功後、交付 callback 前重驗父視圖及祖先存活、根生命週期與標記，以及實際工作 context 的取消與最早期限。拒絕時有界回收新交易和租約，保留清理錯誤，callback 執行零次。僅獨立子情境取消或逾時且父仍有效時，允許父處理該錯誤。
4. 將最後准入判定記為併發歷史的分界。鎖內只做狀態轉移，不持鎖執行 callback、SQL 或使用者函式。已放行的獨立工作仍受原有 context 取消與期限約束，父 rollback-only 本身不撤銷其獨立結果。
5. 根的 Nested 深度從 0 起算，第一層為 1。每次通過准入保留一個序號與一次累計額度。退出只退深度，回滾不退累計。超限拒絕時不執行 SQL 或 callback。Required 不增加，RequiresNew 新根重置且另受 `MaxRequiresNewDepth` 管理。等於上限允許，第 9 層或第 129 次拒絕。呼叫端捕捉超限錯誤後仍能繼續，向外傳出則依外層政策處理。
6. 設定鍵提議 `uow.max_nested_depth`、`uow.max_nested_count`。既有組態缺省套用 8／128，顯式非法值啟動時拒絕。直接 Go 建構的新增欄位零值採預設，負值拒絕。同步 `kernel/config`、`kernel/app`、兩種 Manager 建構路徑、Bookstore、profiles、CLI 與範本。舊有必填正數政策不放寬。

### 3.3 資料庫、路由與裝飾器

- 由 Manager 編排內部儲存點操作。擁有該連線的 Adapter 以受控 Executor 執行建立、回滾至該點及釋放。只用框架產生的安全識別字，禁止從 DTO 或業務字串組 SQL。首版以 PostgreSQL、MySQL InnoDB、檔案式 SQLite 為實證範圍。替代資源缺能力時明確拒絕，不能借用 Pool、退回 Required 或改開 RequiresNew。
- 維持依賴方向。UOW 定義所需內部能力及失敗分類，SQL 方言、驅動錯誤和連線占用歸屬 Adapter。禁止將 pgx、MySQL 或 SQLite 匯入 Domain／Application。維持現有交易介面的第三方實作者可編譯，能力以擴充契約接入。
- 檢查 `persistence/{database,postgres,mysql,sqlite,tenantdb}` 與 `events/{database,postgres}` 包裝鏈。逐層轉交 DB key、交易需求、儲存點能力、Flush、BeforeCommit、Prepare、CommitFailureOutcome、Release 和租約責任。成功、拒絕、失敗與 Panic 均不得漏釋放或重複釋放。
- Nested 固定使用根取得的實體資源與 transaction-local RLS。路由 A 改為 B 時，原根與 Nested 留在 A，新獨立根依當時設定解析，舊租約待原根完成才釋放。SQLite 維持同資源祖先已取得寫入權時拒絕第二個 writer 的保護，驗收包含儲存點控制操作對寫入狀態的影響。

### 3.4 支援的交易操作與資料庫鎖（D16）

- 允許受控讀取及能參與同一筆交易的業務 DML。SAVEPOINT、ROLLBACK TO、RELEASE 僅供 Manager 經 Adapter 的控制路徑使用。業務 Executor 的 Exec、Query、QueryRow 及相應寫入變體須在交給驅動前拒絕未支援操作，保留原因並使根受阻。驗收涵蓋 DDL、改變 autocommit、手動交易控制、多語句及可執行註解。
- MySQL 業務表使用 InnoDB，業務帳號與部署用 Migration 帳號分離。限權與執行前拒絕要分別驗證。原型僅測受控 SQL 子集，不能以首個關鍵字推斷任意 SQL 或預存程序都安全。自訂 Adapter 缺少必要保證時拒絕 Nested。
- 區分「送出前已拒絕」與「送出後失去交易控制」。前者在確認根回滾後可回 RolledBack。後者若無法確認交易完整性，即使驅動後續 Rollback 沒有回錯，仍回 Unknown。Commit 未嘗試時使用清理失敗分類，已送出且確認遺失時使用提交不明分類。
- 局部回滾不保證釋放所有鎖。SQLite 單純建立及釋放儲存點不取得業務 writer 標記。真正寫入後即使子層撤銷，保留同資源祖先寫入保護至根結束。分別驗證框架拒絕第二個 writer，以及獨立連線實際競寫的結果。

### 3.5 SQL Adapter 取消登記競態（D14）

`persistence/database/sql.go` 的 `beginTransaction` 在 Begin 成功後透過 `context.AfterFunc` 登記取消清理。逾時可能使 `finish` 進入 `closeConnLocked`，同時另一端仍在寫入 `stopCtxWatch`。此路徑由 MySQL 與 SQLite 共用，也影響未使用 Nested 的操作。

由同一把 `session.txMu` 保護監聽器的登記與停止函式的保存，和既有交易結束、清理讀取共用同步邊界。取消回呼須等登記完成後才讀取該欄位。保留有界清理、單一連線釋放責任及原始取消原因，不能用延遲或停用取消避開競態。P4 同時驗證競態偵測、未進 callback、父仍可寫及後續資源可用。

<a id="branches"></a>

## 4. 分支完成、事件與自訂資源的隔離

### 4.1 所有權

| 擁有者 | 保存內容 | 何時可見或失效 |
|---|---|---|
| 根 operation | OperationID、資源租約、交易、生命週期鎖、單調序號、根標記、最內層視圖、加入計數、完成權限與封閉狀態 | 只有根能決定 Commit、Rollback、釋放及最終通知 |
| Nested 分支 | 最近父分支、分支識別、深度、局部原因、封閉狀態、加入計數、分支回呼與資源增量 | 成功安裝後才對父可見。結束後子 context 與 handle 失效 |
| Required 視圖 | 直接父視圖、有效選項、期限、所在分支與存活狀態 | 共用當前分支，退出只結束視圖及歸還加入計數 |
| Local Handler 受控視圖 | 所屬根與本次 Handler 的有效期間、同步 Required 子視圖及允許的完成操作 | 每次派送獨立建立，Handler 返回即封閉。下一個 Handler 不沿用前一個視圖 |
| Ambient 容器 | 各 package 私有 `ambient.Var[T]`、受管值、Local FIFO、Outbox FIFO、待 flush 清單 | Nested 建立新容器，RequiresNew／Detach 清掉父資源槽位。不得把共用指標誤認為已隔離 |

沿用 `Scope.ID()` 目前用於根操作關聯的語意，避免改變事件 correlation 和 Ent 對交易的判定。另以子 ScopeID 辨識局部錯誤與通知，Required 沿用所在邊界。登記時保存所屬 OperationID 與 ScopeID，後續合併只移轉通知責任。檢查 handle 必須同時檢查活動視圖，單靠相同根 ID 無法防止父 handle 被子層誤用。

### 4.2 進出分支的順序

```mermaid
flowchart TD
    A[通過准入並建立子容器] --> B[同交易建立儲存點]
    B --> B1{重驗活動視圖、根標記與期限}
    B1 -->|通過| C[執行 callback 並封閉子視圖]
    B1 -->|拒絕| X
    C --> D{根仍有效且無未結束的同交易工作}
    D -->|否| X[標記根並通知不可提交]
    D -->|是| E{業務及所有候選合併成功}
    E -->|否| F[回滾至儲存點]
    F --> G[釋放儲存點並逆序清理]
    G --> H[捨棄增量並保留局部失敗通知]
    E -->|是| I[釋放儲存點並逆序清理]
    I --> J[重驗根與分支後一次安裝所有候選值]
    H --> K[父層依局部錯誤決定是否繼續]
    J --> L[父層繼續，等待根結果]
    B -.控制失敗.-> X
    F -.控制失敗.-> X
    G -.失敗.-> X
    I -.失敗.-> X
    J -.資格失效.-> X
```

1. 保留分支後建立隔離容器。資源建立失敗時逆序釋放已取得項目。建立儲存點失敗不得進 callback。 成功建立後仍須通過 §3.2 的交付前重驗。
2. callback 結束即封閉分支。檢查未歸還的 Required、活動孫層、游標、取消、延遲錯誤與根標記。已受阻時只做清理，不執行後續業務合併。
3. 無局部錯誤才為每一個已寫入資源計算候選父值。合併函式在鎖外執行，不可改寫父物件。只有可驗證的業務拒絕或不合法候選值可改走局部撤銷。使用者函式 Panic、控制錯誤、資源清理異常均升級至根。
4. 局部撤銷必須確認 Rollback To、Release 和清理全部成功。成功合併則必須先 Release 且完成逆序清理。任何步驟失敗均保留主要錯誤和次要原因，不能回報「已局部復原」。
5. 安裝是框架持鎖下的單次狀態轉移。先重驗最內層歸屬、存活祖先、根標記、父資格、子 context 取消與期限，再切換全部已備妥資源、佇列與回呼歸屬。安裝期間不能呼叫使用者程式或做可能失敗的 I/O。RELEASE 後至安裝前若已取消，停止安裝並升級為根回滾，不能再依賴已釋放的儲存點。第二項候選拒絕時第一項不可留下變更。
6. 退出時歸還活動位置、取消子 context。所有已開始但延遲返回的寫入、事件驗證及回呼登記，都要在實際修改容器前持鎖重驗。不能只在入口檢查一次或靠縮短 slice 復原。

### 4.3 公開泛型資源與快照

- 提議公開型別化 Registry、`Register[T]`、`Load`、`Store` 與 VO 專用資源。每個自訂資源需名稱、種子值及純合併函式。啟動時拒絕空名、重名、無效初值、nil 合併函式。Manager 建立後封存註冊，靜態與動態路由共用此政策。VO 型別本身免註冊。
- 根從隔離的種子開始，子層持有自己的增量。一般泛型子值從零值起算，VO 未寫入以明確缺值表示，不能憑空建立非法零值。以寫入旗標區別未寫與明寫零值。孫層首次寫入時能穿過未寫父層，未寫子層不覆蓋父值。
- 一般值於初值、讀、寫、合併雙方及合併結果建立快照。支援已實測的純值、陣列、可安全複製的指標、map、slice、interface、位元組與 UTC 時間。拒絕循環、函式、channel、指標 map key、非 UTC 時間及不能檢查的私有可變狀態。經認證的不可變 VO 可直接按值傳遞。
- 複製保護不涵蓋來源同時被其他 goroutine 修改、部分重疊 slice 的底層別名關係或外部快取。設定並測試遞迴與節點防護，不把節點數當成位元組上限。合併函式不能捕捉可變父狀態、發送訊息或執行外部副作用。
- `SaveChanges` 只 flush 當前範圍的待寫項目。具緩衝的儲存庫須分支管理待寫清單。子 flush 不能消耗父清單，已 flush 的項目不得合併後重寫。即時 SQL 仍須檢查視圖。沒有可隔離策略的緩衝資源不得宣稱支援 Nested。

<a id="outcomes"></a>

## 5. 失敗分類、可觀察結果與通知

### 5.1 判斷次序

先確認錯誤所屬的根和分支，再看根是否受阻，最後判斷能否局部復原。應用服務只在「同一根仍可用、該子層已確認回滾、業務原因明確可接受」三者都成立時繼續。

| 來源 | 邊界與處置 |
|---|---|
| Active 期間的 Nested callback 回傳業務錯誤、其中 Required／Command 一般失敗、局部 `SetRollbackOnly` | 標記最近邊界。內層吞錯也不得合併。復原成功才回傳局部失敗，外層可選擇傳出或處理 |
| 根內沒有 Nested 的 Required 失敗、強制根回滾 | 根永久受阻。重複標記保留首因，可附加次因，nil 原因使用根標記 sentinel |
| Completing 期間受控 Handler 或同步 Required 失敗、框架內部要求回滾 | 標記根，即使 Handler 捕捉內部錯誤也不能恢復提交。外部強制根回滾仍遵守 D07 |
| 控制操作失效，無法確認交易完整性 | 根立即受阻，保留控制及清理原因。最終依 §3.4 回 Unknown，不能通知已確認局部回滾 |
| 已知可恢復的唯一鍵衝突 | Adapter 在原始驅動錯誤處分類。實驗覆蓋 PG 23505、MySQL 1062、SQLite 1555 的指定情境。仍須完成儲存點回復，不以錯誤字串或業務包裝單獨決定 |
| 其他 SQL 故障、死鎖、資源或身分衝突、並行誤用、未完成的同交易工作、取消、Panic | 停止同根工作並升級至根。MySQL 1213、SQLite `INSERT OR ROLLBACK` 和連線終止納入反例 |
| 非法 Store、不可隔離的事件、Schema 或大小檢查失敗、Local 超限、完成階段失敗 | 可靠性或框架契約失敗，阻止根提交。與純合併政策拒絕候選值區分 |
| 根 Commit 才發生的延遲約束 | 由根判定終態。即使之前曾成功 Release，仍不可發成功通知 |
| 獨立 RequiresNew 失敗 | 依獨立 OperationID 歸屬。被外層捕捉不直接污染父層，繼續傳出父 callback 時依父自己的退出結果處理。未解決的獨立 Unknown 另列於關聯結果 |

### 5.2 讓呼叫端知道是否還能提交

提議保留 `Scope.SetRollbackOnly(error)`，另以套件函式提供 `ForceRootRollback(ctx, cause)` 與 `RollbackStatus(ctx)`，避免直接擴張既有 Scope 介面。狀態至少能識別可繼續、局部已標記、根已標記、無效視圖，並帶相符的 OperationID、分支識別及可追溯原因。

| 判斷時機 | 提議的 Go 識別 | 呼叫端可依賴的事實 |
|---|---|---|
| 當前 Nested 已標記 | `ErrNestedRollbackOnly` | 該分支不可合併，尚未確認資料庫復原 |
| Nested 返回且撤銷完成 | `ErrNestedRolledBack`、`NESTED_ROLLED_BACK` 及可用 `errors.As` 取得的局部錯誤 | 指定分支已復原，保留 OperationID、ScopeID 和 cause，仍須確認父根狀態 |
| 根已標記 | `ErrRollbackOnly`、`UOW_ROLLBACK_ONLY` 及可辨識的根錯誤 | 該 OperationID 已不能提交。Nested 返回當下即可辨識，最終 Outcome 仍待清理判定 |

- `SetRollbackOnly(nil)` 依最近邊界選擇 sentinel。單純局部標記並完成撤銷時，前兩項均可辨識，`errors.Is(err, uow.ErrRollbackOnly)` 為 false。根受阻時同根的判斷為 true。查詢目前資格須核對 OperationID 與 `RollbackStatus(ctx)`，避免把其他獨立根的 cause 當成本根標記。
- 標記操作回 nil 只表示接受。外部 `ForceRootRollback` 在完成中回 `UOW_BUSY`，已關閉回 `UOW_CLOSED`，無 Scope 回 `UOW_REQUIRED`。§7.1 的受控完成視圖可記錄內部失敗，該權限不延伸至被保留的舊 context。
- 活動標記及最終 Outcome 分開呈現。即使根錯誤被吞掉、改成業務錯誤或與獨立根錯誤合併，最外層仍產生代表自身的結果。Go 根錯誤保留 cause，另提供型別化的關聯結果供非 HTTP 呼叫端取得。
- `transport/http/response.go` 的 Problem 保留 `code`、`operationId`、`outcome`，增補可省略的 `transactionCode`、`relatedTransactions`。內部保存 cause，外部經白名單輸出，不傳 SQL、DSN、Token、私密欄位或堆疊。OperationID 不授予查詢權限。

| 測試情境 | HTTP | code | transactionCode | outcome |
|---|---:|---|---|---|
| 局部復原後外層成功 | 2xx | 無錯誤物件 | — | 根確認提交後才回成功 |
| 根被標記，應用吞錯回 nil | 500 | UOW_ROLLBACK_ONLY | UOW_ROLLBACK_ONLY | rolled_back |
| 根被標記，外層另回已分類業務錯誤 | 409 | COUPON_EXPIRED | UOW_ROLLBACK_ONLY | rolled_back |
| 單純業務拒絕而根確認回滾 | 409 | COUPON_EXPIRED | UOW_ROLLED_BACK | rolled_back |
| 無法確認清理 | 503 | UOW_CLEANUP_FAILED | UOW_CLEANUP_FAILED | unknown |
| 已嘗試 Commit，結果不可判定 | 503 | UOW_COMMIT_UNKNOWN | UOW_COMMIT_UNKNOWN | unknown |
| 父確認回滾，子 RequiresNew 提交不明且錯誤向外傳出 | 503 | UOW_COMMIT_UNKNOWN | UOW_ROLLED_BACK | rolled_back |
| 父已標記且確認回滾，合併業務錯誤與子提交不明 | 503 | UOW_COMMIT_UNKNOWN | UOW_ROLLBACK_ONLY | rolled_back |

**D13 的欄位歸屬。** `operationId`、`transactionCode`、`outcome` 必須來自同一個對外根操作。`code` 表達整體錯誤。遞迴剖析包裝及合併的錯誤，僅列與本次失敗相關、允許公開且未解決的獨立結果，按 OperationID 去重，排除本根。無關聯項時省略陣列。下例對應表中父確認回滾、子提交不明的情境。

```json
{
  "status": 503,
  "code": "UOW_COMMIT_UNKNOWN",
  "operationId": "parent-id",
  "transactionCode": "UOW_ROLLED_BACK",
  "outcome": "rolled_back",
  "relatedTransactions": [
    {
      "operationId": "child-id",
      "transactionCode": "UOW_COMMIT_UNKNOWN",
      "outcome": "unknown"
    }
  ]
}
```

409 為已測示例，沿用其他業務碼及身分、期限等既有映射。未解決的 Unknown 優先於業務錯誤及逾時。以上例而言，應以子操作的原冪等鍵重新授權對帳，不能用父回滾推論子資料不存在或無條件重跑整筆命令。已確認 Committed 後的傳輸或序列化失敗遵守 §5.6。Application、Job、Consumer 依相同的型別與歸屬判斷。

### 5.3 回呼的結果與順序

- 每個回呼在登記時保存來源 OperationID 與 ScopeID。成功子層沿原位置併入父層，不提前通知。若祖先撤銷，已合併後代跟隨其 Outcome，但仍使用各自的登記 ScopeID。只有根確認成功才按註冊順序呼叫 `OnCompleted`。
- 已確認局部撤銷的分支捨棄成功回呼，凍結自己的 RolledBack、ScopeID 和原因。於根完成資源清理後，在父層處置序列的對應位置，依序呼叫該分支的 `OnFailed` 和 `OnDisposed`。後續根 Unknown 不改寫已確認的局部結果。
- 未能確認局部撤銷時，回呼跟隨實際根結果。未結束的子孫與 Required 必須在父層收尾時封閉，已登記的回呼只轉交一次。遲到的退出不得重新合併、覆蓋活動分支或再通知。
- 每個回呼使用獨立 HookTimeout，沒有舊 Executor。隔離回錯、Panic 與逾時，記錄失敗並繼續後續通知。保證範圍是存活程序內的生命週期，需耐久的工作使用 Outbox。

<a id="values"></a>

## 6. Domain Value Object、集合與 Entity 投影

### 6.1 型別認證和實例驗證

在現有 `domain` 根套件增加基底、認證、相等性與集合。維持標準函式庫依賴，無須 Runtime、UOW 或事件模組。前輪 `domain/plain` 引用同層子套件 `domain/vo` 曾被匯入契約拒絕，改置根套件已通過受影響邊界檢查。

| 層次 | 規則與責任 |
|---|---|
| 型別 | 具名 struct 直接按值嵌入零狀態基底，具值接收者 Validate 及實際私有值欄位。拒絕純標記、間接包裝、指標、任意參照與可變欄位。首版採已驗證的 bool、字串、整數、認證子 VO、框架集合。浮點與原生 time.Time 不直接視為 VO 原子欄位 |
| 自動認證 | 以具體型別快取形狀、欄位及驗證資訊。檢查錯誤方法集、巢狀型別與遞迴邊界。快取不替實例背書，零值與每次 Store、合併、入列、解碼的結果仍要驗證 |
| 私有巢狀欄位 | 以 go/types 在宣告套件產生如 `NestedValues` 的存取方法。手寫者遵守相同契約。核對數量、順序、實際型別及完整來源內容，再遞迴驗證。不得用業務相等性掩護漏欄或換值 |
| 不可變性 | 建構與輸出集合不得外洩底層可變儲存，更新回傳新值。維持私有欄位，不生成公開 setter。建構或重建由 Domain 執行不變量檢查 |

### 6.2 三種用途分開判斷

| 用途 | 判準 | 反例 |
|---|---|---|
| 業務相等 | 具體型別相同，預設全部值欄位遞迴相等。特殊型別明示單一比較依據 | 同目錄、大小寫正規化後相同的 SKU 可忽略 caption |
| 狀態與投影正確性 | 比對來源契約所有應保存欄位，含未參與相等性的欄位 | caption 改成 Updated 仍必須 Store，不能用 Equal 略過 |
| 序列化正確性 | 比對指定版本明示的 wire 欄位、必要值、語意鍵唯一性與敏感欄排除 | caption 可配送，secret 不配送。VO 相等不代表兩份 payload 相同 |

比較覆寫須純粹、確定、對稱、可遞移，拒絕空比較依據與指標限定的覆寫。Equal、Hash、List、Set、Dict 和巢狀比較共用同一語意。不同部分使用不歧義的長度分隔。程式內 Hash 只用於加速，不能當持久 ID、wire 順序或相等的唯一證據。業務誤將幣別排除仍可能產生合法但錯誤的比較規則，需由領域測試保護。

- List 保留順序。Set 建構按輸入順序，完整語意鍵重複時保留第一筆的所有欄位，包含 caption 等非比較欄位。要更新代表值須明確替換。Dict 以鍵值對輸入，拒絕重複語意鍵。兩者比較均與插入順序無關。反序建構的 Set 即使業務相等，也可能保留不同代表值而產生不同 wire。從 wire 解碼時兩者都拒絕重複，須在去重造成資訊遺失前辨識。
- 鍵可含其他集合，不要求 Go `comparable`。不要把原生 map 作為唯一建構、輸出或偵測重複的入口。原生 `==`、`!=` 和 map 不會採用框架語意。
- ArchGuard 對具體型別、別名及內含自訂比較 VO 的型別檢查原生比較和 map key。檢查嵌入形狀、私有欄位、可變參照、Validate、覆寫方法集、子欄位存取及重複 wire 名稱。靜態分析無法從 any 或僅限 comparable 的泛型內部可靠反推所有型別，仍須執行期檢查和 API 使用測試。

### 6.3 Entity 及既有模組

Entity → VO 的投影須有獨立來源斷言。以 Book 驗證標題、ID、版本、Tenant、Scope Kind、Owner、Actor 和狀態，逐欄替換成合法但錯誤的值必須被抓出。ExtraProperties 中自訂 struct 內含 slice 時，明確轉換為不可變集合。若需重建 Entity，由 Domain 的重建路徑保留原 ID 和版本，避免用重設版本為 1 的新建流程。

`platform/statemachine` 的 `StateChangedEvent[E,S,T]` 透過 Transition 帶有 Entity。提供顯式快照投影並同步調整歷程 Handler、事件註冊型別與消費端。用含私有欄位的 Entity 驗收，不得在隔離失敗時退回共享指標。`modules/serialnumber` 的 CapacityWarningEvent 作相容對照。Ent 借用交易的 OnCommit 只代表該 handle 結束，根完成後的快取更新使用 UOW 回呼，可靠通知走 Outbox。Bob、Ent 都不得自行控制根交易。

另盤點依賴回滾標記或完成通知的既有模組。Settings 的 `RunAtomic` 與 `deferPublishInUOW` 必須檢查標記和登記結果，保留原始錯誤。Process Manager 的逾時取消登記、Policy、Blob 與 Webhook 的回滾標記列入相容性驗收。後四者只確認有忽略回傳值的呼叫點，未判定已發生與 Settings 相同的故障。

<a id="events"></a>

## 7. 事件、版本化 Codec 與 Broker 限制

### 7.1 排隊與根完成

1. Local 與 Outbox 共用受管 FIFO 的分支流程，各有自己的容器。Local 在入列、取出與交給各 Handler 時隔離快照，避免 Publisher 或前一個 Handler 改動後續觀察值。認證 VO 可安全按值使用。
2. 子層沿用父已用的事件額度，成功時在原位置合併增量，失敗時退還該增量的事件額度。兄弟分支不能洗掉已用額度。Nested 累計次數不退還。事件原因鏈深度與 Nested 深度分開計算。
3. 根進入 Completing 後停止一般加入，依序 flush、按 Priority 與註冊順序迭代排空 Local、批次間再 flush。每個 Handler 使用單獨的受控視圖，可同步呼叫 Required、追加 Local／Outbox、記錄內部失敗並於封閉前登記完成回呼。仍須驗證身分、期限及存取限制。禁止新開 Nested、RequiresNew。
4. Handler 返回即封閉該視圖，檢查尚未歸還的同交易工作。未完成、逾時、超限、Handler 失敗或內部已標記失敗均阻止根提交。過期視圖不能再登記或寫入，已登記的失敗及清理回呼各移交一次。回呼登記權限與外部強制根回滾權限分開。
5. Local 排空後再次檢查活動視圖、加入數與根標記。通過後由 `events/database` 與 `events/postgres` 保留內層委派，將 Outbox、成功所需 Audit 和啟用冪等時的結果寫進同一交易。對帳 permit／counter，禁止重複插入。
6. Prepare 後在同一生命週期鎖下封閉新加入及回呼集合，重驗活動位置已回根、無未完成子工作、資源已歸還、未取消且無根標記。只有 Manager 可在取得最終資格後嘗試一次 Commit。鎖內只核對狀態，SQL、回呼和清理在鎖外執行。
7. 確認結果、釋放資源後依 §5.3 通知。Local 已執行的外部效果無法回收。已回滾的 Local／Outbox 不得交付。FIFO 只約束根內處理及 Append 順序，不承諾 Broker 全域順序。

### 7.2 產生碼與版本轉換

- 一般同形 VO 在來源型別上顯式宣告對外名稱與版本資訊，產生同 package 的私有 wire struct、具名版本編碼及解碼入口。原型採 `wire`、`since` 標籤及 `EncodeV1`、`ReadV1` 等名稱。未宣告欄位不出現在 wire。跨 package 透過子 VO 已公開的版本 Codec 串接，不讀外部私有欄位。
- 以目標版本逐欄判斷有效區間，原型的 `since`、`until` 為含端點的版本界線。缺省按明示契約的支援範圍處理。非法數字、超出支援範圍、反向區間、未知或重複的版本標記須在生成時失敗，指出型別及欄位。使用已發布 Schema 和獨立歷史樣本比對，不允許未來版欄位進入舊格式。
- 產生工具使用 go/types 解析真實型別與方法集，固定輸出順序。支援明確手寫投影、手寫子存取或版本 Codec。遇重複宣告、缺少對應版本、無法明確映射或產生碼過期，回報型別、欄位及版本，不生成寬鬆替代格式。產物可重生、可編譯、無手改。
- 解碼到暫存值，區分缺漏、null 及合法零值，嚴格比對欄名，拒絕重複鍵、錯誤大小寫、未知或私密欄位、溢位、尾隨資料與非法子值。依 Domain 受控重建，再建構集合、逐層驗證。成功才一次替換接收者，失敗保持原值。
- 編碼前逐一檢查目標版本所有外送字串的 UTF-8，不能拼接後才驗證。解碼在 JSON 函式庫替換非法輸入前檢查原始位元組及 Unicode 跳脫序列。拒絕單獨高位或低位 surrogate，接受合法配對及真正的 U+FFFD。任何失敗都不覆蓋接收者。
- List 按原順序輸出。Set 和 Dict 採確定性排序，Dict 以鍵值對陣列傳輸。編碼前依目標版本重建驗證。兩個 V2 鍵若只差 revision，降到不帶 revision 的 V1 即發生碰撞，必須拒絕。版本刻意省略欄位須有明示語意，不能靠相等性或零值猜測。
- Integration Event 保留明確 Schema 與既有 snake_case Envelope。產生碼免除重複同形 DTO，事件與 VO 不同形或涉及敏感轉換時仍使用專屬契約。不得直接對全私有 VO 做寬鬆 JSON 編碼，實驗已重現合法 JSON `{}` 落庫。
- Producer 與 Consumer 分別驗證版本。Upcaster 只轉換工作副本，保存原始 Envelope、Event ID、完整 owner、版本、指紋與重播資料。V1 缺 revision 解為 0 僅是測試契約。新增選用欄位時驗證舊讀者相容性，舊版嚴格解碼不能接受的變更須升版並保留舊版讀取能力。

### 7.3 可靠發布的大小預檢

| 階段 | 實作責任 |
|---|---|
| 組裝 | Broker Adapter 提供已知容量與實際標頭計算方式。由組裝層注入 Publisher，避免 Outbox 依賴 NATS 或在每筆業務交易中查網路。已配置容量檢查的路由缺必要資訊時明確報錯 |
| 入列前 | 補齊 Trace、Event ID 與路由資訊，檢查可信 owner。編碼為自有位元組，以獨立副本做 Registry 驗證，重編碼有變動即拒絕。維持 1 MiB Envelope 限制，另檢查最終 Envelope bytes 加該 Broker 計入的標頭 bytes 不超過其有效上限 |
| NATS | 用與 Send 相同的 MsgId、ExpectedStream 等實際標頭計算，不固定扣除樣本的 80–88 bytes。總長相等允許，多一 byte 即拒絕並標記根。入列後保存不可變 wire，flush 使用該快照 |
| 提交後 | 若配置在排隊期間改變，Worker 仍按實際 Send 及持久化 ACK 判定。保留 lease_token、重試、dead-letter 和告警。不可將預檢成功當作 sent，不得降級 direct send |
| 接收 | 驗證 Producer、完整 Envelope 與版本，按消費群組和事件 ID 去重。同 ID 異內容隔離。持久化後 ACK，處理時重新授權，以同一交易完成業務更新及 processed |

佇列容量、單則訊息大小、Local 數量與 Nested 次數是不同限制。分別保留錯誤來源，不能用其中一項替代其他檢查。

### 7.4 跨模組交易邊界紀錄

| 操作與責任 | 交易所有權與可見時點 | 失敗、外部效果與恢復 |
|---|---|---|
| Application 執行 Nested | 父根持有唯一交易。子 SQL 在同交易內可見，受管候選值在安裝後才對父層可見 | 局部回滾清除增量。根提交前不得把結果公布為已持久化，亦不建立獨立的成功冪等結果 |
| Application 執行 RequiresNew | 子 Manager 獨立取得及完成交易，子根確認 Commit 後獨立生效 | 未處理的 Unknown 依 §5.2 列出子 OperationID 和結果。若父後續失敗，已提交的獨立效果須由業務選擇是否補償 |
| 根 Command 完成 | 根 Manager 持有交易。業務資料、必要 Audit、Outbox、冪等成功結果同時提交 | 未確認提交時不回寫入成功。原鍵對帳需包含租戶、完整 Scope、Principal 和操作名稱，重播重新授權 |
| Outbox Worker 配送 | 以短交易認領，交易外 Send，另以目前 lease_token 更新 | Broker 確認後才可標 sent。確認與狀態更新之間中斷可重送，沿用原 Event ID |
| Inbox 接收及處理 | Receiver 先持久化再 ACK。Worker 的行鎖、業務修改與 processed 屬另一筆同根交易 | 依 consumer group 和事件 ID 去重。處理崩潰後按原狀態恢復，外部副作用另用穩定冪等鍵 |

<a id="work"></a>

## 8. 實作工作包與相依

工作以可單獨審查的契約和測試切分，依[倉庫目錄指南](../docs/guides/repository-layout.md)歸屬。每包先建立能辨識缺陷的測試與預期，再改程式並保留紅綠證據。表內路徑是現有責任位置或預定新增位置，不表示檔案都已存在。

| 工作包 | 依賴 | 主要位置與交付內容 | 退出條件 |
|---|---|---|---|
| P0 契約與測試基線 | 本計畫核准實作 | `design`、`docs/adr`、`scripts/contracts.py`、`scripts/contract_matrix.py`、`tests/contract`、`tests/verification`。依 §2 修訂，登錄不變量、錯誤及 API 相容性，依 §9 將 D01–D17 映射到 V01–V16 與正式子案例，先保存現版及原型的失敗對照 | 需求、案例、交付映射一致。正負向入口與歷史行為分開。未交付案例不得標 Verified |
| P1 Domain VO | P0 | `domain`。基底、自動認證快取、實例驗證、比較與集合，明確區分語意鍵和完整狀態，Set 首筆優先與 Dict 重複拒絕 | V10–V11。獨立消費模組不必註冊 VO，Domain 匯入邊界通過 |
| P2 產生碼與 ArchGuard | P1 | `tools/archguard`、預定 VO 產生工具、`cmd/pangolin`、外部模組 fixture。存取方法、版本區間、Unicode 與嚴格 Codec、手寫入口、過期產物及錯誤定位 | V10–V12。重生無差異、消費端編譯、舊版樣本及非法輸入通過 |
| P3 UOW 生命週期與通知 | P0 | `persistence/uow`、`kernel/config`、`kernel/app`、`application`。活動祖先與計數、完成權限、最後准入、局部與根 sentinel、終態、關聯結果、狀態查詢及回呼來源 | V01–V08 的管理器層測試。Required、RequiresNew 未使用 Nested 時的原契約與刻意改變處均有斷言 |
| P4 資料庫與路由 | P3 | `persistence/{database,postgres,mysql,sqlite,tenantdb}`、`events/{database,postgres}`。內部能力、錯誤分類、儲存點、包裝轉交、路由、取消登記與釋放同步、受控 SQL、InnoDB 限權及 SQLite writer | V01–V09、V15 三庫交易層驗收及 Begin 逾時 race 回歸。缺能力者明確拒絕，同根無第二次 Begin，連線可復用或確實丟棄 |
| P5 受管資源與分支完成 | P1、P3、P4 | `persistence/uow`、預定內部快照套件、`kernel/ambient` 使用端。Registry、受管值與 FIFO、安裝前重驗及候選安裝、分支 flush、隔離回呼 | V02、V06–V10。第二資源拒絕、清理失敗、並行封閉、祖先撤銷均無部分安裝 |
| P6 Local 與既有消費者 | P2、P5 | `events/local`、`platform/statemachine` 及其歷程儲存、`modules/serialnumber`、`persistence/{ent,bob}`、Bookstore 與 §6.3 列出的通知消費者。受控 Handler、Settings 原子性及通知、投影與快照、既有呼叫點遷移 | V03、V05–V07、V09–V11、V13、V15–V16。既有發送者、Handler、生成的 Ent Client 及選配模組分別在所屬 Go Module 通過 |
| P7 Outbox、Codec 與 Broker | P2、P5 | `events/{distributed,outbox,database,postgres,nats,inbox}` 與組裝入口。完成階段未歸還工作檢查、不可變 wire、版本轉換、預檢、交易內保存及對帳 | V12–V15。三庫真實配送及邊界超限驗收，失敗沒有誤報成功 |
| P8 入口、範本與文件 | P3、P6、P7 | `transport/http`、`application`、Job／Consumer、`observability`、`examples`、`internal/scaffold/assets/runtime`、文件網站。同步 Problem 的父根及關聯交易結果、操作紀錄、設定、教學及生成專案 | V03–V05、V15–V16。使用者能區分可繼續、只能回滾、已回滾與結果不明，外部範例可編譯執行 |
| P9 累積驗收與交付證據 | P0–P8 | `tests`、既有 CI、`docs/evidence` 及里程碑映射。驗證升級、故障、效能、可替換 Provider 與文件 | 全部適用驗收同 commit 通過，無必要 skip，依正式 Gate 更新狀態 |

P1 與 P3 可在 P0 後分開進行。P6、P7 共用 P5 的分支語意。**先讓內部測試可驗證儲存點，待資源、事件、回呼、通知與准入保護完成，才在可交付組裝中啟用 Nested。** 不對外提供只能回滾 SQL 的過渡版本。

P3 定義視圖生命週期及權限，P6 接入 Handler，P7 在 Outbox 保存前核對資格，P3 的 Manager 負責 Commit 前最後封閉。P4 對取消登記競態負責，P8 使用 P3 的交易歸屬輸出 Problem。工作包各自驗證其所屬層，跨包案例在依賴就緒後以正式入口合跑，P9 彙整同基準結果。

<a id="acceptance"></a>

## 9. 驗收矩陣與品質門檻

### 9.1 從原型轉成產品驗收

V 編號是本文測試群組，正式子案例依 P0 映射。原型名稱是重現線索，禁止把刻意重現錯誤的測試直接當成產品成功條件。每組都要對正式入口執行，以獨立斷言驗證結果。 §9.2 是同一矩陣的具體子情境，與本表一併驗收。

| 群組 | 對應契約與原型線索 | 必驗行為 |
|---|---|---|
| V01 傳播 | A03、A17–A21、A27、A43–A44，`required_options_still_fatal` | 有無父層、讀寫、交易、隔離、期限、未知值、缺能力、跨身分與資源矩陣。記錄 Begin、callback、交易身分與 SQL 次數 |
| V02 最近邊界 | A22、A31，`nearest_required`、`nearest_command`、`nearest_explicit`、`nearest_grandchild` | 根與子層分別吞錯和傳出。子 2 撤銷只留 1、3。孫層成功仍能隨祖先撤銷，局部失敗不清除根標記 |
| V03 強制通知 | A14、A22、A42，`deep_admission_*`、`boundary_alert_*` | 直接標記、Required 失敗、Nested 強制根三種來源，交叉三種後續傳播，均零 callback。驗證 §5.2 各欄位、原始原因與機密遮罩 |
| V04 獨立准入 | A23–A26、A44，`deep_opening_new_*`、`deep_inflight_new` | 入口已阻止、Begin 被暫停、callback 已進入、已提交四種歷史。檢查子租約、獨立 ID、父結果及 SQLite writer 限制 |
| V05 封閉及終態 | A05、A28–A29、A32–A35、A39–A40，`deep_late_force_*`、`deep_cut_before_*` | 完成時要求回滾不得假成功。PG／MySQL 提交前與回應遺失均可為 Unknown，但獨立對帳分別空與已寫入。SQLite 以可驗證的本機故障路徑測試 |
| V06 未完成工作 | A30、A34、A38，`deep_unfinished_*`、`deep_overlap_races` | Required、子層、孫層、未關游標及同步退出。禁止提交，已登記失敗與清理各一次。清理不明回 Unknown，下一筆正常 |
| V07 回呼與次序 | A04、A36–A38、A55，`two_levels_restore_budget_and_fifo`、`child_rollback_then_root_unknown` | Local 與 Append 次序 1、5、4、6，回呼比對註冊位置、ScopeID、OperationID、次數與各自 Outcome。錯誤、Panic、逾時不改根結果 |
| V08 容量與負載 | A26、A30、A55，`review_limits`、`deep_limits`、`deep_load`、`deep_depth_load` | 驗證正式預設 8／128 的等於上限、超一、回滾累計與新根重設。提高測試限額後驗證深鏈。8 個並行工作各 8 根，分別核對 32 成功、32 局部撤銷、64 清理 |
| V09 受管狀態 | A31、A41，`staged_reject_second`、`untouched_value`、`boundary_custom_flush_scoped_true`、`deep_physical` | 明寫零、未寫、孫層首次寫、第二項拒絕、清理失敗、待寫清單、錯 Manager、晚到操作。路由 A 只見 1、2，B 只見 4、5 |
| V10 VO 與投影 | §4，`aca_projection`、`deep_client`、`TestDeepArch` | 逐欄來源核對、合法錯投影、私有子值遺漏或順序錯誤、集合隔離、重建不重設版本、Entity 快取污染對照、靜態正負例 |
| V11 比較與集合 | §4，`TestNonComparable`、`aca_native`、`aca_accept` | 自反、對稱、遞移、相等必同 Hash、不同型別、分隔碰撞、等價查找、集合順序、重複鍵、caption 改變仍保存 |
| V12 編解碼 | A16，`TestCodec`、`TestPriorContract`、`TestVersions` | 16 組非法輸入及接收者不變。舊資料、欄位漂移、跨 package、重生一致性與並行編碼、升降版、重複鍵與私密欄位 |
| V13 事件隔離 | A04、A16、A50–A51、A55，`late_outbox_success_true`、`handler_and_publisher_snapshot`、`deep_cross` | 入列後修改、驗證器變更、子層關閉後才返回、同一事件多 Handler、衍生事件、Outbox 原始位元組與版本內容。未提交事件不配送 |
| V14 大小預檢 | A50–A52，`deep_size`、`deep_budget_*` | 框架上限、實際標頭及路由變化、總長恰好及超一。正式防護超限時業務與 Outbox 均 0，正常時 Worker 收持久化 ACK 才標 sent |
| V15 交易與恢復 | A06–A09、A11、A33、A53–A54、A60–A62 | 三庫實際重複鍵、PG 延遲約束、MySQL 死鎖、SQLite 整筆衝突、連線終止。驗證 RLS、必要稽核、成功冪等結果、容量、重送、Inbox 去重、撤權後重播拒絕 |
| V16 相容與交付 | §13.1–§13.6、A82 | 外部模組、舊呼叫端與裝飾器、三種 Profile、產生的應用與文件範例、效能基準及現有累積 Gate |

<a id="verification-d12"></a>

### 9.2 D12–D17 的修正與驗收對照

以下使用封存中的測試名稱定位。每一列都要有可判定失敗的獨立斷言。除註明引擎或純 Go 測試外，交易案例須在三庫執行。§11.2 記錄原型觀察，表內的正式驗收仍為 Planned。

| 決策、工作包 | 群組與案例線索 | 操作及必驗結果 |
|---|---|---|
| D12、D04 · P3／P6／P7 | V05–V07、V13 · A30、A32、A36–A38 · `review_required_in_drain` | 用 channel 保留 Handler 啟動的 Required，確認第二列已執行 INSERT 再讓 Handler 退出。子返回前獨立連線應見 0 列，無 Outbox 或成功回呼。根回滾並保留 Busy，遲到的業務錯誤不追加通知 |
| D12、D07 · P3／P6 | V03、V05–V07、V13 · `fixed_handler_lifetime`、`review_settings` | 先後兩個 Handler 依登記順序各通知一次，第一個保留的視圖不能再寫入或登記。有效同步 Required 可登記，外部 ForceRootRollback 仍回 Busy。核對 Local、業務資料、Outbox 及回呼次序 |
| D12 · P6／P8 | V13、V15–V16 · `review_settings` | Settings 的 root、child、drain 各保存及通知一次，discard 均無。RunAtomic 寫入後失敗，在 Active 捕捉、受控 Required 捕捉或向外傳出都留下 0 列並保留原因。另覆蓋 §6.3 其餘呼叫點拒絕標記或登記時的處置 |
| D13 · P3／P4／P8 | V03–V05、V15 · A23–A25、A33、A42 · `review_independent_unknown` | 獨立子已提交後截斷 ACK，錯誤傳出父 callback。核對子持久化 1 列、父確認回滾、兩個 ID 不同。逐欄驗 Go 與 §5.2 的 HTTP 503、子 Unknown 和父 RolledBack。對照已由父單獨處理的子失敗不自動標記父 |
| D13 · P3／P8 | V03、V05、V16 · `fixed_joined_unknown` | 父強制標記加上業務錯誤及兩份相同子錯誤。父 transactionCode 為 UOW_ROLLBACK_ONLY，子 Unknown 只列一次，整體 503，原因可追溯且公開回應無私密內容。測舊客戶端及無關聯時省略欄位 |
| D14、D03 · P3／P4／P5 | V01、V03、V05、V09 · A28–A29 · `review_force_during_savepoint`、`review_cancel_after_release` | SAVEPOINT 成功後接受強制標記，子 callback 零次。RELEASE 成功後、安裝前取消子 context，禁止候選安裝，根回滾，資料與 Outbox 都是 0，子失敗和清理各一次 |
| D14、D08 · P3／P4 | V04–V05 · A26、A28–A29、A34 · `review_cancel_during_begin`、`fixed_deadline_begin` | 真實 Begin 成功後分別主動取消與等待 deadline。保留 Canceled／DeadlineExceeded，callback 零次，未取消的父仍可寫。重播每庫連續六次逾時，以 Linux `-race` 驗證 §3.5 登記及清理，檢查租約、交易和連線只收回一次 |
| D14 · P3／P5 | V01、V06、V09 · `review_parent_before_required`、`review_concurrent_required` | 同步 Required 內 Nested 寫入兩列成功。以屏障保留該 Required，改從舊父 context 進入兄弟 Nested，回 Busy、子 callback 零次、根留下 0 列。獨立 RequiresNew 平行案例仍須通過 |
| D15、D02 · P3／P5 | V02–V03、V05 · A22、A42 · `review_local_nil` | Nested 內 SetRollbackOnly(nil) 同時可辨識兩個局部 sentinel，根 sentinel 為 false，父可用並提交 1 列。對照無 Nested 時及明示強制根時的不可逆標記 |
| D15 · P3／P5 | V07 · A36–A38 · `review_scope_ids`、`fixed_ancestor_hooks` | 成功與撤銷兩分支各一次 OnDisposed，分支 ID 不同且 OperationID 相同。孫層成功後祖先撤銷，孫層的失敗及清理各一次，均為原孫層 ID 與 RolledBack |
| D16 · P4 | V01、V09、V15 · A27、A32 · `review_ddl_control`、`fixed_transaction_guard`、`fixed_permissions` | 在寫入後嘗試 CREATE、TRUNCATE、COMMIT、改 autocommit、多語句、可執行註解及私設儲存點。執行前拒絕，業務及 Outbox 皆 0。另以 MySQL 限權帳號核對 InnoDB、DDL 拒絕 1142、DML 與受控撤銷後只留第一列 |
| D16 · P3／P4 | V05、V15 · A33–A34 · `fixed_lost_control` | 預先釋放儲存點使 Rollback To 失敗，當下阻止根提交。交易完整性不能確認，最終 UOW_CLEANUP_FAILED、Unknown，失敗及清理皆收到 Unknown。獨立連線事後查得 0 列不回寫原結果 |
| D16 · P4 | V04、V09、V15 · A26 · `review_lock_after_undo`、`fixed_writer` | 更新既有 id=7 後局部撤銷。根結束前另一連線競寫，同條件下 PG／MySQL 成功、SQLite Busy，根退出後皆可寫。SQLite 另驗空儲存點後可開獨立 writer，真寫入撤銷後拒絕同資源第二 writer |
| D17、D06、D10 · P2／P7 | V12、V16 · `TestFuture`、`TestCodec`、`tmp/versions.sh` | 將 revision 標成 since=3，V1／V2 無此欄，V3 可往返，V2 拒讀且接收者不變。零、超界、非數字、反向、拼錯、重複版本標記六組均須拒絕並定位欄位。核對重生無差異 |
| D17 · P2／P7 | V10、V12 · `TestReviewUnicode` | 兩個欄位分別為十六進位 C2、A2，雖串接合法仍拒絕編碼。裸 FF、單獨高位與低位 surrogate 不能覆寫舊值，合法配對及真正 U+FFFD 解碼後保留原字元 |
| D17、D05 · P1／P2 | V11–V12 · `TestReviewSet`、`TestCodec` | 用相等 SKU 和不同 caption 正反序建 Set，各留第一筆 Old／New，Set 及 Offer 業務相等而 wire 不同。另驗 Dict 重複鍵、wire Set／Dict 重複與降版鍵碰撞均拒絕 |
| D12–D17 整合 · P6／P7／P9 | V12–V15 · `deep_cross` | 在啟用整合保護的發布與消費 Manager 下，錯版拒絕、局部撤銷的事件不出現。逐欄與位元組核對 V1／V2、升版及原始 Envelope，Outbox sent 兩筆、JetStream 持久化 ACK、每筆重複接收後 Inbox processed 和業務結果各兩筆 |

### 9.3 如何判定通過

- 建立獨立參考模型，記錄每次進入、標記、封閉、回復、合併、提交和通知。模型只用邊界堆疊、預期資料與通知序列，不呼叫正式合併或相等性實作來算預期值。用可重播 seed 補足多層操作歷史。
- 以 channel 或資料庫鎖屏障固定交錯，記錄先後關係。故障注入覆蓋建立、準備、Rollback To、Release、Dispose、根 flush、Handler、Outbox、Commit 前後、清理及回呼。反向停用保護時應能重現缺陷，產品測試只接受防護成立。
- 三庫跑實際 migration、Adapter 和獨立池對帳。分別比對業務、Outbox、permit／counter、Audit、冪等、Inbox、Local 執行軌跡與回呼。PG 驗證受限應用角色及 FORCE RLS。JetStream 使用檔案持久化、實際 Producer 驗證與重複接收。不能以 SQL 字串、Mock、業務 Equal 或單純測試數字代替。
- 按[開發與驗證指南](../docs/guides/development.md)執行受影響套件和所屬子模組的快速檢查，包含 `python scripts/contracts.py check`、`python scripts/release_manifest.py --check`、`python -m unittest discover -v -s tests/verification -p test_*.py`、`go test -count=1` 搭配實際套件，以及受影響套件的 vet。分別確認乾淨環境可重生程式碼及模板。
- 正式驗收沿用 [T1–T7](../tests/quality/standard.json) 與既有工作流程。涵蓋 Windows、Linux race、原生 fuzz、負向測試、三庫、Bookstore E2E、模組及範本、演練與三語網站。整體手寫 statement 至少 92%，各框架 production package 至少 90%，依原始計數判定。選配模組從當版清單取得。
- 記錄 commit、規範摘要、工具鏈、映像、Profile、seed、重現命令、原始結果與對帳。必要 skip 視為失敗。效能分別量測冷／熱認證、Equal、Hash、編解碼、快照配置、深層與多兄弟合併、無 Nested 路徑與根完成延遲，連同原版對照保存。微基準不外推服務容量。

<a id="release"></a>

## 10. 相容性、觀測與上線條件

### 10.1 升級檢查

| 影響面 | 遷移與相容政策 |
|---|---|
| 既有 Go API | 保留 `Within`、Required 零值、RequiresNew、Scope 及現有建構入口。新增公開 struct 欄位須檢查未命名欄位初始化的來源相容性。用外部 Go Module 實編舊呼叫端，記錄需遷移的呼叫 |
| 既有錯誤處理 | 根受阻後的新操作提早拒絕。依目前 OperationID、分支 ID、局部結果與根狀態判斷。保留錯誤鏈，處理標記或登記失敗，不自動 Detach。檢查 §6.3 的五個模組 |
| 自訂資源與 ORM | 遷移共用待寫清單、按指標快取及借用交易成功通知。逐一確認包裝鏈轉交能力，無法隔離的資源拒絕 Nested，仍保留符合原契約的非 Nested 路徑 |
| 資料庫部署 | 確認業務與 Migration 帳號分離、InnoDB 能力、受控 SQL 路徑與 SQLite 同資源寫入限制。對照未啟用 Nested 的取消及連線清理行為 |
| Local payload | 盤點私有欄位、非 UTC、任意 Entity、循環及未受控參照。移至明確投影、UTC 時間或可安全快照的 DTO。同步更新依具體型別註冊的 Handler，不靜默捨棄欄位 |
| 發布與消費 | 先部署能讀取新舊版本的 Consumer，再啟用新 Producer。對照歷史 payload、未送 Outbox 與未處理 Inbox。版號、事件 ID、原始 bytes 和去重身分不因升版而改寫 |
| HTTP 客戶端 | 保留既有業務 code 映射及 outcome／operationId，驗證嚴格解碼客戶端對選用 transactionCode 和 relatedTransactions 的相容性。說明 Unknown 的優先順序、對帳對象與禁止無條件重試 |

本設計沿用現有交易、Outbox 與 Inbox 儲存模型，分支資料只存於根操作生命週期。未規劃為儲存點另建資料表。若將來引入持久化格式變更，須另依正式 schema、migration 及歷史升級程序驗收。

### 10.2 觀測與恢復

- 分開記錄本根與相關操作的 OperationID、登記分支識別、深度、累計次數、處理階段、原因類別、最終 Outcome 與清理耗時。追蹤局部撤銷、根升級、被拒絕的准入、逾時回呼、Unknown、超限、配送重試及 dead-letter。Metrics 使用有限枚舉，租戶、事件及操作 ID 不作 label。
- 回報錯誤時保留原始原因鏈，禁止輸出 payload 敏感值。Unknown 由獲授權的操作查詢與原 Idempotency-Key 對帳。查無紀錄不代表確定失敗。已確認提交不因後續回呼、取消或 HTTP 失敗改寫。
- 發生資料不一致、回呼重複、跨 owner、資源洩漏或結果誤報時停止擴大使用，阻止新 Nested 業務流量並排空現有操作。不要自動改用 Required 或 RequiresNew。回退應用版本前確認舊消費端能處理已發布資料，必要時保留新版消費端，按原 ID 繼續配送與核對。
- 說明文件涵蓋三種傳播模式的選擇、局部與根錯誤分支、VO 建構／集合／產生碼、Entity 快照、容量和對帳。同步 `docs/site/content/data/unit-of-work.md`、`docs/site/content/events`、Domain 教學、範例、操作手冊及現行英文／日文內容。保護已發布的 versioned docs。

### 10.3 完成定義

核對D01–D17均有正式契約和可執行案例，V01–V16 及 §9.2 各子情境有可追溯結果。Package、外部消費端、三庫與真實 Broker、三種 Profile、歷史升級、模板及教學須在同一交付基準通過。依既有流程從 Planned 推進至 Evidence ready，再由正式 Gate 判定 Verified。本文不指定發布版號、日期或推送操作。

<a id="evidence"></a>

## 11. 既有驗證結果與適用範圍

下列皆為同一程式基準的研究證據。路徑相對於倉庫根目錄，位於本機 Git 忽略的 `artifacts/`，乾淨 clone 不含這些封存檔。正式交付須把可重現 fixture 和斷言轉入受版本管理的測試，不能讓 CI 依賴個人目錄。

### 11.1 歷次研究與原型基線

| 原型階段 | 路徑 | 可延用結論 |
|---|---|---|
| 93 例 | `artifacts/nested-probe/README.md` | 手動撤銷 SQL 後，事件與成功回呼仍可能殘留。僅縮短 slice 無法阻止遲到發布。早期 Required 嚴格傳播用於對照 |
| 177 例 | `artifacts/ambient-nested-b/README.md` | 私有子容器、最近邊界、FIFO 額度及候選安裝。逐個改寫父物件會留下部分套用 |
| 213 例 | `artifacts/managed-public-b/README.md` | 公開泛型資源、快照、獨立 Go 消費端、未寫與零值區別。驗證現有事件型別相容風險 |
| 309 至 386 例 | `artifacts/nested-integration/README.md` | 兩種基底對照、VO 認證與投影、版本 Codec、Ent Driver、路由與 HTTP、三庫 JetStream 往返。早期 comparable 鍵限制由末輪補驗 |
| 459 例 | `artifacts/nested-depth/README.md`、`verified.log`、`source.zip` | 完整保留上輪 386 組，新增 73 組。PostgreSQL 154、MySQL 154、SQLite 151，無跳過或 race 報告，含預期缺陷與故障對照 |
| 498 組及現版 12 組 | `artifacts/nested-review/README.md`、`stock-final.log`、`final.log`、`review-source.zip` | 複審新增 39 組反例及對照。現版另以相同 commit 的隔離副本驗證，沒有 Nested。對照見 §11.2 |
| 518 組，含直接啟用整合保護的 62 組 | `artifacts/nested-integrated/README.md`、`verify.log`、`source.zip`、`experiment.diff` | 保留 498 組名稱，將 39 組觀察改為修正斷言，新增 20 組，三庫 deep_cross 改用整合保護。適用範圍見 §11.3 |

459 組研究環境為 Linux amd64、Go 1.27.4、PostgreSQL 18.7、MySQL 8.4.13 InnoDB、SQLite 3.54.1 檔案式、NATS JetStream 2.15.3、Ent v0.14.6。Windows Go 1.27.5 用於本機產生及部分前輪驗證。該輪來源 326 檔，SHA-256 為 `0e8f8d201e81118c55720d247c0b58e18abdece0f018a42e5e1c14aa41f0c11c`。各輪重疊，不能加總。

**關鍵對照與限制**

- `depth-first.log` 每庫四項失敗，分別是直接標記與 Required 失敗後仍能進 Required、未結束的 Required 提前提交、未完成孫層丟失回呼。`release-stall.log` 記錄實驗裝飾器漏轉交 Release 導致 pgxpool.Close 等待。修正後重跑，最終測試斷言只釋放一次。
- 實測以兩個獨立 PostgreSQL 容器、兩個獨立 MySQL 容器、兩個 SQLite 檔案驗證路由切換。PG／MySQL 使用真實 socket 在 COMMIT 前關閉，或讀到回應後不交給驅動。SQLite 沿用故障注入。未驗證多節點 HA、實體斷電或任意網路拓撲。
- 早期原型以調高測試上限完成 128 層逐層寫入，另以深度 8、累計 12 驗證第 9 層與第 13 次拒絕。後兩輪已以設計預設 8／128 實測邊界，詳見 §11.2。深度與累計為不同限制，結果不能外推服務容量。
- `codec-domain.log`、`generator-hashes.log`、`guard.log`、`stress.log`、`regression-final.log`、`vet.log` 保存外部模組五輪、生成一致性、ArchGuard、SQLite 指定交錯十輪、套件回歸與靜態檢查證據。實測跨套件產生器涵蓋特定 Batch 子欄位，Upcaster 為明示 V1 → V2。不能外推任意業務轉換、全面靜態防誤用或正式 Producer 認證。
- 效能已有可對照的成本。先前 Windows 單一 DTO 與 Handler 的舊 Bus／受管 Bus 中位數為 2,102／4,609 ns，配置量 2,328／4,616 B。459 組階段的 Linux 固定 Offer 樣本見 `costs.log`，Check／Equal／Encode／Decode 三輪中位數約為 2.60／7.39／10.68／24.83 µs。兩組測試目的和環境不同，該輪亦與其他驗證重疊。用於定位快照與目標版本驗證的成本，不作吞吐量承諾。
- 上述機制原型使用 `ProbeNested` 及個別保護開關，包含刻意停用保護的對照組。後續整合結果亦須和正式公開入口、累積發布 Gate 的驗收分開判讀。

<a id="integrated-evidence"></a>

### 11.2 複審對照與修正後結果

同一程式基準，Go 1.27.4 Linux/amd64、PostgreSQL 18.7、MySQL 8.4.13、檔案式 SQLite 3.54.1、NATS JetStream 2.15.3。以獨立連線對帳，PG／MySQL 的獨立提交確認遺失以真實 socket 重現，SQLite 在 Commit 成功後注入錯誤。複審的 498 組分別為 PG 167、MySQL 167、SQLite 164。另以現版同一 commit 的原始碼副本每庫跑 4 組，合計 12 組。兩輪最終矩陣均無跳過或 race 報告，複審階段的 PASS 包含確認缺陷的觀察。以下對照以複審目錄的 `stock-final.log`、`final.log`、`future.log`、`vo-final.log` 及整合目錄的 `verify.log`、`codec-final.log` 為依據。

| 決策與驗收 | 修正前的證據 | 同一情境的整合原型結果 |
|---|---|---|
| D12 · V05–V07、V13、V15 | 現版及原型在 Handler 啟動的 Required 尚未返回前均已提交兩列並通知成功。Settings 在完成中登記回 Busy，drain 已寫入卻漏發通知。RunAtomic 在完成中被捕捉留下 1 列，一般階段捕捉及向外傳出均為 0 | 逸出工作阻止提交，0 列、無 Outbox、無成功通知。Settings 收到 root、child、drain 通知，discard 無資料及通知。三種 RunAtomic 失敗均為 0 列。受控登記成功，舊視圖拒絕，外部強制根標記仍回 Busy |
| D13 · V03–V05 | 獨立子已寫入 1 列。現版 HTTP 500 將子提交不明碼配上父 ID，未附 outcome。舊原型再混入父 rolled_back 和子 transactionCode | 三庫均為 §5.2 的 503，父 ID、父回滾碼與父結果一致，子 ID 另列 unknown。父強制標記、業務錯誤及重複子錯誤合併時僅列子一次 |
| D14 · V01、V03–V06、V09 | 現版及原型在 Begin 成功時取消仍會進 callback。舊原型在儲存點建立時根受阻仍進 callback，Release 後取消仍提交 1 列、Outbox 及成功通知。另可由舊父視圖進入兄弟 Nested | 回呼前取消、逾時或根受阻均零次進入。安裝前取消升級至根回滾，0 列、無 Outbox，失敗和清理各一次。同步祖先路徑成功，兄弟路徑拒絕。競態另見 §11.3 |
| D15 · V02、V05、V07 | 局部 SetRollbackOnly(nil) 也命中根 sentinel，但父狀態仍可用並提交 1 列。成功子層的處置回呼收到根 ID，失敗子層收到分支 ID | 單純局部失敗只命中兩個局部識別，父仍可提交。成功與撤銷者均保留各自分支 ID，孫層隨祖先撤銷也保留原 ID |
| D16 · V01、V04–V05、V09、V15 | 特權 MySQL 連線在兩列寫入後執行 CREATE TABLE，實際留下 2 列、Outbox 0，回呼誤報 RolledBack。PG 受限角色拒絕在 public 建表，SQLite 撤銷，均為 0 列。此反例限超出一般業務 DML 的操作 | 三庫在送出前阻止受測操作，業務與 Outbox 均 0。MySQL 限權帳號 DDL 回 1142，InnoDB DML 與儲存點可用。故意失去儲存點時回 Unknown。§9.2 的 SQLite 空儲存點、寫入保護及三庫指定 UPDATE 競寫結果均符合預期 |
| D17 · V10–V13、V16 | 原產生器把 since=3 的 revision 放入 V1、V2。C2 與 A2 分欄編碼、未配對 surrogate 被靜默替換。Set 正反序各留 Old 或 New，業務相等且 wire 不同 | V1、V2 排除 revision，V3 成功重建，V2 拒讀不改值。六組錯誤宣告均拒絕。非法字串及跳脫序列不再覆寫，合法配對與 U+FFFD 通過。保留 Set 首筆，拒絕重複 Dict 及 wire 鍵 |
| D09 · V08 · `review_limits` | 複審已按預設值跑三庫 | 修正後重跑。先巢狀進入 8 層，再做 120 次局部撤銷，第 9 層與累計第 129 次拒絕，父成功寫入且新根重新計算 |

### 11.3 整合驗證、競態修正與重現

| 引擎 | 複審案例 | 新增 fixed_ | 整合矩陣 | 直接啟用整合保護 |
|---|---:|---:|---:|---:|
| PostgreSQL | 167 | 6 | 173 | 20 |
| MySQL | 167 | 7 | 174 | 21 |
| SQLite | 164 | 7 | 171 | 21 |
| 合計 | 498 | 20 | **518** | **62** |

- 62 組為每庫 13 組 `review_*` 加上共 20 組 `fixed_*` 及每庫 1 組 `deep_cross`。上述 62 組均在 518 組內。其餘保留既有開關及缺陷對照，不能視為 518 組全部啟用新機制。D17 的外部模組測試另計。
- **D14 首輪與重跑**　 `integrated.log` 僅 SQLite、MySQL 的 `fixed_deadline_begin` 報告資料競態。兩者共用的 SQL Adapter 在實驗前與正式來源逐行一致。§3.5 的讀寫由 `txMu` 同步後，`verify.log` 每庫連續六次等待 Begin 後逾時，均未進子 callback，父隨後可寫。最終 518 組無跳過或 race 報告。另以 `repeat.log` 重跑 SQLite 的 review 與 fixed 三輪 60 組，無競態報告，與主矩陣重疊。
- **事件與 Codec**　 三庫 `deep_cross` 在發布及處理端啟用整合保護，驗證 V1／V2 經 Outbox、JetStream 持久化 ACK、Inbox 重複接收、升版與兩筆 processed。V3 僅驗證生成及讀寫。首次重編發現未使用的匯入，移除後完成重生及回歸。`codec-final.log` 的六個版本負例由獨立產生器程序刻意拒絕，產物重生逐位元組相同。
- **其他證據**　 `external.log` 記錄外部 Go Module 三套件五輪 race，`regression-final.log` 記錄 UOW、Local、Outbox、Domain、HTTP 五套件通過。該副本的 `persistence/database` 沒有獨立單元測試，交易路徑由三庫整合覆蓋。`vet.log` 的 `go vet -copylocks` 通過。`version.log` 記錄工具鏈、映像與容器清理。前輪複審首次合跑因舊測試替換 Local Bus 而停等，`review.log` 保存堆疊，調整測試順序後才取得完整對照。
- **重現方式**　 依 §11.1 各自目錄的 `README.md` 使用快取依賴與指定映像，在獨立目錄解開封存。以 `start.ps1`、`generate.ps1`、`go mod vendor`、`tmp/versions.sh` 和 `matrix.ps1` 重跑整合副本。矩陣內執行 `go test -race -count=1 -v -timeout=300s ./tests/nestedprobe`。在原證據目錄分別執行 `python audit.py` 及 `python confirm.py` 核對歷次紀錄。核對腳本只檢查保存的結果。
- **證據邊界**　 實驗用語句限制不涵蓋任意 SQL、預存程序或第三方 Adapter。Settings 已實測，其他 §6.3 呼叫點保留正式相容性驗收。整合原型沒有交付正式 `Within(...Nested...)` API，未執行完整發布 Gate。現版問題仍待正式修正。

| 封存檔 | SHA-256 |
|---|---|
| `artifacts/nested-review/review-source.zip` | `658a76e82aa399ca9f1f12aab96f050c03d26209e101a2a947a95174cd8aec0a` |
| `artifacts/nested-integrated/source.zip`（334 檔，不含 vendor） | `649cdf251249ba6366d8bcecad1893901231c06d48214fdbcd764910fe61bad6` |
