# panGOlin-framework｜AI Agent、工具與 MCP 模組開發計畫

讓 panGOlin 開發者用一份具型別的操作定義，將 Service 方法或端點提供給 Agent 與 MCP。應用可只使用結構化決策、只部署 MCP，或組裝完整的多組織 Agent。所有交付限於 panGOlin 框架，工具的業務內容由應用定義。

**狀態　Planned（草案）**　對照 panGOlin 0.9.0-dev，提交 `f0f1dba`。範圍限框架，未指定發行版。文中的新增介面、套件劃分與編號均為擬議契約。已確認的需求見第 1 節，既有證據及限制見第 11 節。

## 1. 交付邊界與使用情境

- **工具註冊**。顯式註冊 Service 方法和具型別端點的 `AsTool` 共用一份目錄。
- **決策與執行**。應用可以單獨取得結構化決策，也能讓 Agent 多輪選工具、執行並產生回答。
- **OpenAI 壓縮**。支援自動門檻和應用主動呼叫 `Compact`。
- **MCP**。Server 透過 `tools/list` 和 `tools/call` 提供已註冊且允許公開的工具，Client 連接外部 MCP 以取得及呼叫工具。兩端都支援 Streamable HTTP 與 stdio。框架不預載特定應用的工具。
- **MCP 多組織存取**。同一個 Client 以使用者身分登入後，能在同一租戶內操作該使用者有權存取的各組織。組織由系統管理，無須為 Client 另建組織清單、逐一註冊或切換時重新登入。每次呼叫限定一個目標，由 panGOlin 檢查當前會員資格、操作 Permission 和資源歸屬。
- **Workspace**。程式提供系統範本。組織可依範本新增 Workspace，自訂模型、指令、工具與 MCP。
- **工具政策**。參考 ABP，啟用和核准可分別繼承或覆寫。下層可重新啟用工具，執行仍須通過 panGOlin Permission。
- **核准**。查詢預設自動執行，寫入預設需核准。應用可明示允許低風險自動化。框架提供暫停、核准、拒絕、恢復及可替換的儲存介面。應用提供 UI 與儲存實作。
- **Scope**。支援純租戶與多組織。畫面標示目前 Scope，對話、壓縮內容與核准紀錄按完整 Scope 和身分隔離。

**隔離範例**　同一位使用者在 A 有寫入權，在 B 只有讀取權。在 A 等待核准時切到 B，視窗顯示 B 的歷史，A 的延遲回應只能回到 A。B 的寫入直接拒絕。回到 A 後，若使用者已遭撤權，即使核准通過也不能執行。

## 2. 正式契約差異與裝配

**文件權責**　依實作規範 §1–§4、§5–§9、§13–§18 及工程品質規範 §3、§5 管理。P0 先在實作規範增列正式需求與 §13 案例，再於里程碑規劃書建立唯一交付映射，最後同步架構導覽。此頁的編號供對照，不改已發布契約、版本或驗收狀態。若變更既有公開行為，須另記 ADR、相容性與升級路徑。

**既有行為保留**　保留 `CommandEndpoint`、`QueryEndpoint` 的函式簽名與原有 HTTP 行為。沿用 OP-006 的 MCP HTTP 授權及 OP-007 的選配動態註冊。未安裝 AI 模組時，既有 JWT、OIDC、HTTP 與資料庫部署不增加必要設定、遷移或背景工作。

### 2.1 套件歸屬與直接相依

| 擬議位置 | 公開責任 | 裝配限制 |
|---|---|---|
| `modules/aitools` | 工具描述、目錄、呼叫、核准及結果查詢 Port | 依賴 Application、Scope、Permission 的中立契約。不得反向匯入 HTTP、Agent 或 SDK |
| `modules/aitools/toolhttp` | 具型別 HTTP 橋接與 AsTool | 僅橋接套件依賴工具核心與 `transport/http`。HTTP 核心不匯入選配模組 |
| `modules/ai` | 模型能力與結構化決策 | 獨立於工具、Agent、Workspace、MCP |
| `modules/ai/openai` | Responses、嚴格 Schema、壓縮 | 選配 Go 子模組。SDK 型別限於 Adapter |
| `modules/mcp` | Server、Client、HTTP、stdio | 選配 Go 子模組。Server 接工具 Port，Client 可單獨連線。外部 ToolSource 轉接置於橋接套件，OIDC 由宿主接線 |
| `modules/aiagent` | 多輪執行、事件、狀態與恢復 | 依賴模型契約與中立工具契約。只做對話時不要求工具 Provider。不得匯入 OpenAI 或 MCP SDK |
| `modules/aiworkspace` | 範本、實例、有效政策 | 選配。透過公開 Port 提供設定，不讓工具或對話核心查詢其私有資料表 |

### 2.2 Root DI 與資源生命週期

**裝配入口**　使用 `kernel/runtime.StartRoot(ctx, host, roots...)`。以具名 struct 的指標提供根實例，`DependsOn() []module.Ref` 使用非指標的 `module.Of[T]()` 及必要版本約束。相依項可由載入器建立零值實例，需要宿主設定的實例須明示提供，不能假定相依邊會傳遞設定。以 `ModuleMetadata() module.Metadata` 或 `module.Base` 宣告名稱、SemVer 與必要的 `RequiredScopeKinds`。只有明示需要該 Kind 的組裝才宣告它。

**單一契約擁有者**　由宿主的工具組裝模組直接依賴欲公開之業務契約的擁有模組，逐一接收其匯出的 Application／Query Port。共享 Catalog 由一個模組匯出。多個來源透過明示的來源集合聚合，不讓每個業務模組重複 Export 同一 Token，也不讓工具核心反向依賴業務模組。

| 階段 | 責任與失敗規則 |
|---|---|
| 載入與 PreConfigure | 先驗型別圖、版本、重名及循環。所有模組完成同一階段才進入下一階段。註冊預設值，不解析服務或連外 |
| Configure | 在 `Configure(b module.RootBuilder) error` 透過 `b.Services()` 註冊建構函式。公開契約由擁有者使用 `module.AddAndExportSingleton[T]` 或 `module.AddAndExportOperation[T]`。私有服務不 Export。逐層回傳 error |
| PostConfigure | 契約擁有者明示 Bind 或帶理由的 Replace。靜態宣告可先保存純資料，禁止取用尚未建構的 Registry、留存 Builder 或 Services |
| 封存與啟動檢查 | 先封存 DI，再由 `runtime.Options.StartupChecks` 驗證適用 schema 和部署相容性，接著檢查 Scope Kind。此時尚未進入各模組 Start |
| Start 與 Ready | 依拓撲順序組裝。唯一的目錄擁有者一次收齊工具與端點、驗證並封存，成功後才交給依賴者。最後一個 Start 完成才 Ready。不得依賴無相依邊的同層啟動順序 |
| 失敗與 Stop | 失敗模組回收尚未交付的資源，Runtime 反序停止已啟動模組。DI Cleanup 擁有的資源不得由 Stop 再關一次。失敗或停止後使用新 Host |

**Operation Scope**　組裝模組在 `Start(ctx, rt module.Runtime)` 取得自己的 `rt.OpenScope` 方法，將其作為受限的開啟函式傳給工具工廠。每次呼叫以當前 context 開啟，使用 `module.Resolve[T](ctx, opScope)` 取得 Service。僅能看到自身註冊與直接相依匯出的契約。禁止傳出原始容器、改換擁有者或長期保存 Operation 服務。開啟者在結束時以獨立且有界的清理情境呼叫 `opScope.Close(cleanupCtx)`，保留主要錯誤與清理原因。借用既有範圍時由原擁有者負責關閉。

DI Operation Scope 管理物件存活期，`scope.ScopeRef` 決定資料 owner，UOW 決定交易。三者分開建立與釋放。DI 解析成功不代表已完成授權或開啟交易。

**停止接入**　宿主在 `runtime.New` 傳入 `runtime.Participant`。HTTP 可共用 `web.NewServerParticipant`。依序 Quiesce、限時 Drain、必要時 Cancel，最後反序 Stop。停止接收新工具與背景認領，釋放串流、連線、stdio 子程序及管線。等待核准的操作只保留可恢復紀錄，不阻塞 Drain。

**封存邊界**　封存程式碼定義的工具。Workspace 與外部探索結果以版本化快照更新。不得在執行期間增刪 DI Provider，也不得由工作區設定載入程式。

## 3. 工具公開契約與 HTTP 相容性

**既有 API**　`transport/http/endpoints.go` 的 `WithPermission` 回傳 `EndpointOption`。兩個端點建構函式接收 `opts ...EndpointOption` 並回傳 `(http.Handler, error)`。`Input[Req]` 帶有 Body、Request 與 IdempotencyKey，`QueryInput` 只提供 Request。單靠原始 Handler 無法取得通用工具的輸入契約。

**擬議增量**　維持 package 泛型函式、明示 error、建構期選項和執行期 context。以下兩個入口擇一使用。組裝模組在 Start 取得私有的建置中目錄 `reg`，其工廠已綁定該模組的 `rt.OpenScope`。註冊只保存方法與政策，`ProductQueries` 在每次呼叫時解析。新增套件與函式僅為 API 提案。

```go
// ProductQueries 為業務模組匯出的 Application Port。
type ProductQueries interface {
    Search(context.Context, SearchInput) (SearchResult, error)
}

// 方式一。只公開 Service 方法。
func registerSearch(reg *aitools.Registry) error {
    return aitools.RegisterQuery(
        reg, "product.search", ProductQueries.Search,
        application.QuerySpec{Permission: "Product.Read"},
    )
}

// 方式二。web 是 transport/http，http 是 net/http。
// decode 將查詢參數綁定至 DTO，工具入口直接從 JSON 取得同型別 DTO。
func searchEndpoint(
    ep *web.Endpoints,
    reg *aitools.Registry,
    decode func(context.Context, web.QueryInput) (SearchInput, error),
) (http.Handler, error) {
    return toolhttp.QueryEndpoint(
        ep, ProductQueries.Search, decode,
        toolhttp.AsTool(reg, "product.search"),
        web.WithPermission("Product.Read"),
    )
}
```

**選項與方法簽名**　上例的方法運算式型別為 `func(ProductQueries, context.Context, SearchInput) (SearchResult, error)`。寫入對應擬議的 `aitools.RegisterCommand` 與 `toolhttp.CommandEndpoint`，操作類型明示。對外同時保留一般 Service 顯式註冊和具型別端點的 `AsTool` 標記，不掃描 package，不反射執行任意方法。

`toolhttp.AsTool` 是橋接函式的獨立參數，尾端保留 `...web.EndpointOption`。既有 `EndpointOption` 閉包使用私有型別，外部套件不可直接解析。擬在 HTTP 套件新增中立的具型別端點描述入口，一次解析選項並產生 Handler 與唯讀政策投影，不公開私有結構。`WithResourcePolicy[Req]` 接收已解碼的 Req，Runner 的 `policy.ResourcePolicy` 只接收 context。橋接層在每次呼叫驗證 DTO 後建立專屬的 `CommandSpec`，將本次 DTO 綁入資源檢查，執行時使用交易內的 context。目錄僅保存政策工廠，禁止跨請求共用閉包中的 DTO、冪等 key 或指紋。HTTP 路由及工具全部驗證成功才發布。如無法安全保留政策，啟動失敗，不留半註冊的入口。

**HTTP 與工具輸入對照**

| 情境 | 契約 |
|---|---|
| Query | 既有 HTTP Query 不接受 body，`QueryInput` 僅帶 Request。由 decode 讀取查詢參數。工具使用獨立 JSON DTO，兩入口共用 DTO 驗證。不得把工具參數塞進 HTTP body |
| Command | HTTP 保留 `Input[Req].Body`、Request 與 IdempotencyKey。工具僅接受 DTO，身分、Scope binding 及冪等 key 由可信入口提供 |
| 輸入錯誤 | 依 `transport/http/endpoints.go` 限制大小，拒絕空白、null、未知欄位、重複或大小寫折疊碰撞的鍵及尾隨資料。於原始 JSON 尚未被解碼成 map 前查核。沿用 DTO 的 `Validate() error` |
| 入口檢查 | `WithPermission` 與 `WithEntry` 並存時兩者都須通過。只提供 Entry 的合法 HTTP 端點若要公開，須另有明示工具 Permission。不得省略自訂 Entry |
| 資源與冪等 | `WithResourcePolicy[Req]` 及 `WithIdempotencyHeader` 限 Command。Query 不接受這兩項。`WithResourceCheck` 依賴 Request 時須提供等價的操作檢查。無法重現 HTTP 判斷時拒絕直接公開 |
| 傳輸差異 | HTTP 保留 2xx、204、Problem Details 與 timeout。MCP 依協定輸出，僅共用業務結果和穩定錯誤語意。禁止建立假 Request 或 HTTP 回送 |

**工具描述**　以一份定義保存穩定名稱、版本、Query 或 Command、型別、授權、公開範圍、核准與交易責任。重名即拒絕。輸入和輸出都使用明確 DTO，排除身分、依賴、私密欄位與內部 Entity。多參數方法需具型別 Adapter。分別產生 MCP 與模型 Schema，檢查必填、可省略、nullable、遞迴及不具體型別。無法保留原語意時拒絕並指出欄位。

## 4. Scope、Permission 與執行順序

**入口與 Scope 提示**　Trace、期限與輸入大小限制先行。透過可信認證取得 Principal 和 Tenant。從宿主的可信路由或限定格式的目標欄位取得提示，經 `scope.ScopeResolver.Bind` 取得 binding 後才進入政策檢查，再完整解碼及驗證業務 DTO。若工具參數攜帶目標，入口只先擷取最小提示，後續 DTO 或路由與已綁定 owner 不符即拒絕。無法唯一決定目標時禁止猜測上次使用的組織。

**身分轉接**　HTTP、stdio、Agent、背景恢復各自建立可信情境。由宿主在 context 安裝已驗證的身分與租戶，Resolver 透過 `scope.IdentityReader` 讀出 `(PrincipalRef, tenantID, ok)`。讀取失敗即拒絕。僅傳入 DTO 或自建 Scope 結構不取得權限。保留原身分、代理人與委派來源的限制。實作不可用單純 User ID 重建較寬鬆的身分。

**當前授權**　註冊驗證 `policy.Registry.ValidateForScope` 的 Permission 定義與適用 Kind。可用目錄可借助 `policy.Manager.EffectivePermissions` 投影，再依 Feature、公開範圍與 Workspace 篩選。實際操作使用 `policy.Require` 或執行該檢查的 Application 入口，保留 `identity.CheckDelegation`、目前主體授權、資源政策和上層限制。使用者明確 deny 優先。委派憑證不得超出其 Scope 或權限。

清單、直接呼叫、核准、恢復、冪等重播及結果查詢各自檢查當前資格。撤權或權威不可用時拒絕，禁止沿用過期 allow。長時間工作只持久化授權來源參照。若無法重新驗證原有委派或同意，要求重新授權，不以背景工作者的較高權限繼續。

**重新准入**　每次操作限定一個 `ScopeRef{TenantID, Kind, ID}`。租戶 Scope 的 ID 等於 TenantID。Enterprise、獨立組織與隸屬企業的組織精確比對 owner，設定繼承不擴大資料範圍。新頂層 UOW 由 Manager 在 callback 前呼叫 `scope.Admit` 重新取得權威快照，對新快照判斷權限。revision 更新不等於撤權，舊快照不得作為允許依據。

已准入的短 UOW 按快照完成。Required、Nested 與 RequiresNew 均不得變更 Principal、Tenant 或 Scope。切換時建立新的頂層操作。必要時 `uow.Detach` 只負責離開既有 UOW，仍需驗證身分並重新 Bind。

### 4.1 Application Runner 與交易責任

| 路徑 | 交易及授權契約 |
|---|---|
| 既有 HTTP | 保留既有端點的內部 admit 與 `application.Query`、`application.Command`。後兩者僅管理交易。不可從橋接套件呼叫私有方法或再包一層 Runner |
| Runner 管理的工具 | 以 `application.RunQuery` 配 `QuerySpec` 或 `application.RunCommand` 配 `CommandSpec`。唯讀操作遵守 RLS 所需讀取交易。寫入必須 ReadWrite 且 Transactional |
| Service 自管 | 只在無既有根交易的入口顯式註冊。由公開 Use Case 負責授權、交易和冪等。對拒絕活動 UOW 的 Service，不可直接掛進已開 UOW 的 HTTP callback，須用獨立入口 |
| 模型、外部 MCP、人工等待 | 交易外執行，認領及保存結果各自使用短操作。不得在外部等待期間占用 Executor |

**授權時點**　保留 Runner 既有優先序，依序取操作規格、Runner 設定、`AuthzTimingInUOW`。若選 `AuthzTimingBeforeUOW` 且無 ResourcePolicy，Runner 不會在交易內再次查 Permission。此模式不能單獨滿足敏感寫入及重播的再授權要求。

新增的敏感工具路徑採 `AuthzTimingBeforeAndInUOW` 或既有 `AuthorizedCommandResult[T]`／`AuthorizedQueryResult[T]` 等價雙重檢查。交易內政策必須在冪等重播及 work 之前。若 Service 已處理此契約，沿用它的交易責任，不以額外包裝取代。無法滿足者拒絕公開。參見 `application/runner.go` 與 `application/authorized.go`。

## 5. 核准、交易結果與故障處理

**核准責任**　框架定義 ApprovalStore 的建立、按完整身分及 owner 讀取、條件轉移與原子認領契約。應用提供實作與 UI。查詢預設自動，寫入預設待核准。只有應用明示可自動執行的低風險操作，才可依有效政策跳過核准。需要核准而未提供儲存能力時不得執行。未分類及不可信外部操作不得推定為唯讀。

| 現態 | 合法轉移與條件 |
|---|---|
| Pending | 核准者須具目標 Scope 的核准權。核准、拒絕、取消、到期以相同預期 revision 競爭，僅一項成功 |
| Approved | 重驗發起人、政策、期限及參數。符合才能以 revision 取得一次執行權。已過期、作廢或遭撤權時阻止執行 |
| Executing | 只有本次認領識別可完成。依事實記為 Succeeded、確定失敗或 Unknown。逾時與失聯不等於交易回滾 |
| Unknown | 只允許經授權對帳後確認結果。無法判定時保留 Unknown，不靠重送取得答案 |
| 已拒絕、取消、過期、作廢或已完成 | 禁止再次消耗同一核准。重新申請需新識別並保留原關聯 |

**內容與證據**　綁定完整 owner、發起人、授權來源、適用的 Workspace 和 Run、工具來源及版本、驗證後參數摘要、操作識別與期限。分別記錄核准者、決定時間、理由及狀態版本。實際參數加以保護或保存可驗證的引用。工具版本、來源或內容改變時原核准作廢。恢復須通過原本限制及現行政策，政策放寬不自動消耗已建立的核准。

擬將狀態規則與持久化分離。採 `platform/statemachine.Runner.Fire` 的 Adapter 需要可寫交易並自行保存變更。記憶體或外部 Store 須自行實現相同的條件轉移，不假設 Fire 已保存資料。核准狀態與跨庫業務結果之間不保證原子性。

**本地命令冪等**　使用完整 owner、Principal Kind／ID、operation 與穩定 key。將 Run 及工具呼叫識別映射至穩定的 `CommandSpec.IdempotencyOp` 和 `IdempotencyKey`。外部直呼需獨立且穩定的操作識別，不依賴一次性的傳輸請求 ID。重試不得重生 key，同一 key 換內容須回 `IDEMPOTENCY_CONFLICT`。

配合內建 `persistence/idempotency.Store` 時，`CommandSpec.Fingerprint` 傳入**正規化的 JSON 位元組**，包含工具版本與已驗證的業務輸入。Runner 將此值原樣交給 Execute，Store 內部才計算 `CanonicalFingerprint`。禁止送入摘要位元組或讓不同輸入共用空白預設值。HTTP 的 `WithIdempotencyHeader` 只抽取 key，不能替代冪等執行。

業務寫入前保留 key，必要 Audit、Outbox 和成功結果隨業務同交易提交。保留期涵蓋安全重試窗口。結果不明時在新的已授權讀取 UOW 呼叫 `Store.Query(ctx, operation, key)`。只有 `succeeded` 且結果可解保護時才能回放。`unknown`、`in_progress`、`expired` 均不證明回滾。Application 經中立結果查詢 Port 接入，不假定 Runner 的 IdempotencyExecutor 具有 Query。

**UOW 不變條件**　每次本地操作只使用 `Within` callback 的 context。Required 加入時遵守唯讀限制。子操作失敗標記最近的 Nested 或根 rollback-only，捕捉錯誤不能解除。只有明示且支援的 Nested 在確認局部撤銷後才能依 `uow.RollbackStatus` 判斷是否繼續。工具不私自建立 Savepoint、不重跑 callback、不在同一 Executor 平行執行 SQL。 只有 Manager 確認根交易成功後才發布寫入成功。巢狀回傳及 SaveChanges 都不代表提交。

### 5.1 故障矩陣

| 故障或競爭 | 可觀察結果 | 恢復與對帳 |
|---|---|---|
| 權威失效、撤權、錯 owner | 拒絕執行或讀取結果 | 新操作的業務呼叫數為零。禁止讀回已撤權資料 |
| 兩個節點同時恢復 | 只有一個認領成功 | 以 revision 與認領識別防止過期工作者覆寫。已派送的副作用靠原操作識別對帳 |
| 已認領後程序中斷 | 無法僅憑過期推斷未執行 | 先查原操作紀錄。未確認時保持待對帳 |
| Required 失敗、必要 Audit 失敗 | 所屬交易不得誤報成功 | 由 Manager 完成回滾，保留原始 cause，失敗安全事件獨立記錄 |
| Commit 結果不明 | 保留 Unknown 與 `UOW_COMMIT_UNKNOWN` | 用原 key 經重新授權查詢，查無紀錄仍不可視為已回滾 |
| Commit 成功後傳輸失敗 | 已提交狀態不變 | 按原操作識別查詢，禁止重做已確認寫入 |
| 外部 MCP 回應遺失 | 無法確定副作用時標記待對帳 | 無遠端冪等或結果查詢保證時不得自動重送 |
| 取消、逾時、清理失敗 | 區分執行失敗與清理失敗 | 保留可由 `errors.Is/As` 判斷的原因，獨立有界清理，不覆寫已確認結果 |

## 6. MCP Server、Client 與傳輸

**Server**　`tools/list` 回傳該身分可發現的工具描述。目標未定時只列不洩漏 owner 資料且允許發現的靜態描述，不跨組織聯集設定、資料或權限。分頁游標和目錄快照須綁定原身分與有效版本。過期時重新列舉。`tools/call` 一律重新驗權。需要目標卻無法解析時拒絕，禁止套用上次組織。

**HTTP**　宿主可由 `(*oidcserver.Server).ProtectMCP` 包裝 Streamable HTTP Handler，依 Tenant 的固定 HTTPS resource、issuer、audience 與必要 OAuth scopes 驗證每次請求。資源探索路徑和租戶授權路徑分別正確掛接。DCR 依 OP-007 獨立選配，預設關閉。HTTP 驗證失敗不降級改用其他憑證。

`auth.TokenInfoFromContext` 取回 UserID、Scopes 與 Extra 中的 tenant、client_id、owner。這是驗證結果，尚需透過宿主的可信 IdentityReader、Resolver 與 Application 授權。固定 owner 的既有 Client 不得擴權。一般多組織入口使用同一登入身分，依當次目標檢查會員與 Permission，無須為各組織另建 Client 授權表。OAuth 同意不取代工具核准。

**stdio**　由宿主提供可信身分與 Scope 解析。缺少身分時受保護工具拒絕執行。程序參數及環境來源由宿主明示，stdout 僅傳送協定訊息，診斷與秘密分離。

**Client**　兩種傳輸都提供能力協商、工具探索、呼叫、取消及關閉。依來源識別與工具名稱保存可逆映射，拒絕衝突。連線、使用者憑證與探索快照隔離於對應安全情境。外部描述與唯讀提示不授權。目的地與可啟動程序由宿主控制。外部工具經本地政策後才能提供 Agent，不自動重新公開給其他 Client。

**外部信任邊界**　外部 MCP 只使用該目的地的憑證，禁止轉送入站 Bearer 或將秘密放入模型輸入。依已允許的來源、遠端工具 ID、Schema 版本保存可逆名稱映射。描述、Schema 或連線設定改變後使舊快照失效，已核准操作不得改指其他工具。限制輸出量、資料欄位、時間與重導目的地，遠端錯誤及內容不得提升權限或覆蓋本地指令。

**呼叫結果**　協定層錯誤與工具執行錯誤分開。工具失敗使用 MCP 的 `isError`，回傳穩定代碼和安全訊息，未授權者不能藉錯誤辨識其他 owner。成功的結構化輸出須符合宣告的 Output Schema。HTTP 層保留既有認證挑戰與錯誤對映，不將內部 cause、SQL 或憑證傳給模型。

**待核准**　建議回傳 `isError=true`、擴充碼 `APPROVAL_REQUIRED`、明確的「尚未執行」訊息及不具授權力的操作識別。應用核准後呼叫框架恢復，由受保護的查詢入口取得結果。此為框架擴充，不假定所有 IDE 能續接，也不靠自動重試輪詢人審。

## 7. AI、OpenAI 與 Agent

### 7.1 模型能力與 Decision

模型生成、串流、工具呼叫、結構化輸出及壓縮採小型能力介面，透過 constructor 注入。宣告需要的能力若未提供，固定組態在啟動時失敗，動態 Workspace 在儲存或啟用時拒絕。禁止靜默改用其他模型或移除嚴格驗證。

**Decision**　擬議簽名為 `ai.Decide[T](ctx, model, request) (DecisionResult[T], error)`。回傳具型別 Value、用量與可用的回應識別。OpenAI Adapter 以 Responses API 處理結構化輸出，區分省略與顯式 null。模型拒絕、超限、不完整、Schema 不符、解碼失敗或取消均不可把零值 T 當成有效決策。此入口不註冊或執行業務工具。

### 7.2 對話與壓縮

分開保存可閱讀歷史與模型下輪使用的上下文。自動模式由 OpenAI Adapter 設定 `context_management` 的壓縮門檻，顯式模式由應用呼叫 `Compact`。門檻與模型由設定提供。驗證供應商能力，避免同一版上下文同時送出兩次壓縮。

以完整回傳視窗作為顯式壓縮後的候選版本，保留原生項目、順序、工具呼叫識別與輸出配對。未結束的工具呼叫及核准紀錄獨立保存，壓縮不得消耗或重做操作。以原 Scope、Principal、Workspace、對話、供應商設定及預期 revision 條件寫回。失敗或衝突時保留最新成功版本，不得用空白、部分結果或舊回應覆蓋。

**資料送出與撤權**　送往模型前限制允許的業務欄位與資料量，驗證該 Workspace 能使用此來源。權限、模型、連線憑證或資料政策改變時重新判定是否能沿用歷史、壓縮項目及遠端續接識別。無法確認可重用時只由仍有權讀取的內容重建，否則開始空白上下文。讀取歷史與再次送出分別授權。

用同一視窗切換 A、B 時，宿主以框架回傳的 Scope 識別顯示所在位置。切換不改寫在途工作的 owner。舊回應即使晚到，也不得顯示於另一個 Scope 或寫進另一條對話。

**完成判準**　單獨使用 Decision 無須工具服務。兩種壓縮方式都須保留後續回合的工具配對，衝突寫回不得覆蓋較新結果。線上模型行為與模擬回應分開保存證據。

### 7.3 執行、事件與恢復

每輪依當前情境取得有效工具。模型要求的工具名稱只能經本輪來源映射解析，呼叫前仍重驗版本、身分、輸入與有效政策。多個呼叫預設逐一處理，以各自的呼叫 ID 保存輸入、結果和順序。遇待核准時保存未完成項目再暫停。允許並行時各自建立獨立頂層操作，不共用同一 Executor。

設定步數、工具數、Token、輸出大小及期限上限。達到上限或取消後停止新增工作，已派出的副作用依第 5 節確認結果。模型、MCP 和等待人審期間不持有資料庫交易、Rows、Operation 物件或已結束的 HTTP context。

**持久化與恢復**　`RunStore` 保存狀態、revision、呼叫進度及認領識別。`ConversationStore` 保存使用者歷史，`ContextStore` 保存模型視窗。開始時 Created → Running。等待時 Running → WaitingForApproval。核准後依第 5 節認領並恢復 Running，拒絕或過期則記錄原因並停止該操作。終態為 Completed、Failed 或 Cancelled。結果未知時先轉為待對帳，禁止重送，對帳後才決定可否繼續。

先保存可識別的工作與呼叫，再派送。結果保存後才推進下一輪。若分屬不同儲存系統，利用相同操作識別和條件寫回修復進度，不能承諾跨庫原子性。背景恢復重驗執行服務及原發起人。不具備可恢復儲存的組裝不得宣告可跨程序恢復，缺少必要 Port 時在執行前拒絕。

**串流與通知**　提供開始、文字增量、工具選擇及結果、待核准、恢復、壓縮與終態事件。每筆包含原 Run、Scope 與順序識別。接收者需重新驗證存取權，宿主按順序與原 Scope 顯示。斷線不代表命令回滾。串流採有界緩衝，慢速接收方不得阻塞交易提交。可靠跨程序通知走版本化 Integration Event 與 Outbox，可靠性不依賴串流或完成回呼。

## 8. Workspace、資料隔離與運維

**管理邊界**　程式定義具穩定識別及版本的範本。具目前 owner 管理權的使用者可由範本建立多個 Workspace，管理模型、指令、工具及 MCP 連線。分別註冊使用、管理、連線維護及核准的 Permission。管理權不自動取得對話、業務資料或秘密。更新須比對 revision，停用後阻擋新請求並在下次操作及恢復時重新判斷。範本或工具升版不自動擴張已存在的授權。

**設定解析**　共用工具政策逐欄定義 `settings.Definition{Inherit: true, DisallowUserLayer: true}`。依 `platform/settings/settings.go` 的單欄優先序，由高至低取第一個有效值。Workspace 的覆寫由其公開 Port 合併，並非新增的 `settings.Layer` 或 Scope Kind。

| 優先序由高至低 | 值來源及限制 |
|---|---|
| Workspace | 僅套用當前 owner、該實例明示的欄位。未設定往下取值，false 是有效覆寫 |
| 當前 Scope | Organization、Enterprise 或 Tenant 只讀自身設定，不讀其他同層資料 |
| 父 Enterprise | 僅限有父企業的 Organization。須透過可信 Ancestry 解析，獨立組織跳過。權威故障不能當成無父層 |
| Tenant | 非租戶 Scope 才追加此層，避免重複讀取 |
| Global、Config、Default | Config 需接 `WithConfiguration` 並明示布林轉換。Default 取 Definition 宣告的值 |

設定各欄獨立解析，允許下層將 Enabled 從 false 改為 true，亦可覆寫 RequiresApproval。清除後恢復繼承。對未明示低風險自動化的寫入，拒絕將核准關閉為自動執行，設定錯誤時不得放行。Permission、Feature 限制、應用可公開範圍與鎖定設定不能被 Workspace 繞過。解析失敗或版本無法確認不得使用舊快取放行。

`Inherit=false` 不讀父層、Global 或 Config。現行內建繼承只識別 tenant、org.enterprise、org.organization。替換 Provider 使用相同 Kind 時遵守相同契約。新增自訂 Kind 若需繼承，必須另提供明示解析契約，不能宣稱既有 Settings 會自行識別。

**資料責任**　Workspace 模組負責範本、實例、政策與連線設定的公開管理 Port。Agent 負責對話、上下文與 Run，AITools 負責核准和結果對帳 Port。由應用提供核准 UI 及 ApprovalStore 實作。其他可替換儲存須明示持久性、版本和恢復能力。組裝者經 constructor 提供 Adapter，Application 不匯入具體 SQL、外部 SDK 或 HTTP 實作。

| 資料 | 分區、識別與一致性 |
|---|---|
| Workspace、工具政策、連線設定 | 完整 owner 加實例 ID 及項目識別。revision 用於條件更新。密鑰只保存受控參照 |
| 對話及模型視窗 | 完整 owner、Principal Kind／ID、Workspace 或獨立設定識別、Conversation ID。以 revision 防止晚到結果覆蓋，跨輪延續不以 Run ID 分割對話 |
| Run 與工具呼叫 | 對話鍵再加 Run ID，工具呼叫再加來源與 Call ID。直接 MCP 呼叫以獨立操作 ID 關聯，不要求建立虛構對話 |
| 核准與冪等 | 核准以完整 owner、發起人及核准 ID 隔離。冪等唯一鍵依第 5 節，指紋是內容比對值，不可加入唯一鍵讓同 key 異內容穿透 |
| 快取、連線及憑證 | 明示應用、版本、完整 owner、Principal、Workspace 或獨立設定、來源、授權及設定 revision。使用者憑證不得按 URL 全域共用 |

**資料庫 Adapter 契約**　採 Entity-First 與方言中立 Repository。依實際需求用 `database.EntityMeta[T]`、`datafilter`、`seed.EnsureEntities[T, K]` 與 `database.DialectFromConfig`。全域程式範本不建立虛構 owner。業務資料明示 TenantOnly 或 ScopeAware，ScopeAware 表參照中立 `resource_scopes`，唯一鍵及同 owner 外鍵包含 TenantID、Kind、ID。不得依賴 Organization 私表。PostgreSQL 設定 transaction-local RLS 與 FORCE RLS，應用角色不得為 superuser、table owner 或具 BYPASSRLS 權限。MySQL、SQLite 仍必須在查詢及約束精確隔離。

**部署與相容性**　由模組擁有的版本化 migration 在部署期依相依順序前進，啟動只檢查相容性。舊應用未選配時無新增必要 schema。若有歷史資料，先確定來源 owner 與可對帳的回填方式，再收緊約束。禁止把既有組織資料自動降級為租戶。未完成 Run 或核准須先排空或移交才可移除 Provider。

**觀測與清理**　必要業務稽核與寫入同交易。失敗安全事件另行記錄。保留操作識別、來源、原發起人與可用的代理人識別、政策版本、結果、耗時與用量。預設遮罩 Prompt、密鑰、參數、壓縮項目及敏感回傳。Metrics 不使用 Principal、組織、對話或 Run ID 作無界標籤。

使用 Host 注入的 `clock.Clock` 判斷期限與保留時間，使用 `clock.TimerClock` 管理定時器與可取消退避。禁止自行讀系統時間或在 DML 依賴資料庫目前時間。到期清理須尊重未完成核准、有效重試窗口及待對帳結果。

## 9. 實作工作包與相依

**擬議編號**　AI-001 至 AI-014 對應 AI-A01 至 AI-A14，各有一個主責工作包。沿用既有編號，增補子情境不另造交付狀態。前置欄標示交付順序，執行期相依依第 2 節判定。P0 用公開 Port 與獨立消費者 fixture 確認組裝邊界。P3 與 P4 分別驗收 MCP 及 OpenAI Adapter 的實際行為，P6 彙整同一提交的累積證據。正式 ID 以實作規範收錄為準，排程與交付狀態以里程碑規劃書為準。

| 工作包 | 前置 | 主責範圍 | 退出條件 |
|---|---|---|---|
| P0 契約與裝配 | 現行框架 | 正式需求、公開 Port、Root DI、相容性、失敗案例 | 需求及 §13 案例先入規範，交付映射無缺漏或重複，零選配組裝不引入 SDK |
| P1 工具核心 | P0 | 靜態註冊、Service 與 Endpoint 橋接、Scope 與 Runner | 兩入口政策一致，不能公開的端點明確失敗。P2 完成前需核准的工具不能執行 |
| P2 核准與對帳 | P1 | 狀態轉移、認領、結果、撤權 | 併發恢復只有一次合法消耗。未知結果不盲目重送 |
| P3 MCP | Client 可自 P0 開始。Server 依 P1，核准整合依 P2 | 雙向 HTTP、stdio、OIDC 與 ToolSource | Client 獨立可用，Server 不依賴 Agent，兩種傳輸符合授權與關閉契約 |
| P4 AI 與 OpenAI | P0，與 P1 並行 | 模型能力、Decision、串流、壓縮 | 獨立決策可用。供應商上下文可續接且不跨 owner |
| P5 Agent | P4。工具路徑另依 P1、P2，外部工具整合依 P3 | 多輪執行、事件、恢復、限額 | 純模型與工具模式分別可組裝。中斷、晚到回應與未知結果可對帳 |
| P6 Workspace 與整體交付 | 管理契約可自 P0 開始，整體整合待 P1–P5 | 政策、持久化、管理 Port、範例、累積驗收 | 三種 Profile、適用資料庫、獨立子模組與相容性均具同提交證據 |

## 10. 驗收矩陣與品質門檻

| 需求／案例 | 主責 | 操作與可判定結果 |
|---|---|---|
| AI-001／AI-A01 | P0 | 純框架、單獨 Decision、MCP Client、Server 的契約消費者分開編譯。缺必要 Port、循環、私有或間接契約越界拒絕。啟動失敗與停機都只清理一次 |
| AI-002／AI-A02 | P1 | Service 與端點的 Query、Command 分別註冊。DTO 與業務結果一致。兩個請求交錯執行時，資源檢查只看到各自的 DTO 和交易情境。重複鍵、未知欄位、非法 Schema、缺等價 Entry／資源政策拒絕。既有 HTTP Query 拒絕 body |
| AI-003／AI-A03 | P1 | 列出後撤權、Bind 後改 revision、委派越界、跨租戶同 ID、治理角色讀子層、權威離線。未准入的業務呼叫數為零 |
| AI-004／AI-A04 | P1 | 驗證各 AuthzTiming、敏感操作雙重檢查、讀取內寫入、Required 失敗、ResourcePolicy 拒絕重播及 Service 自管交易。既有 HTTP 行為不變 |
| AI-005／AI-A05 | P2 | 明示低風險才可自動寫入。核准與拒絕、取消、過期競爭。工具改版、參數竄改、撤權後不得恢復，雙節點僅一方可認領 |
| AI-006／AI-A06 | P2 | 同 key 同內容重播，異內容衝突。認領後中斷、Commit 前後失聯、過期及未知結果均用原識別對帳。獨立連線核對業務、Outbox、Audit 及冪等結果 |
| AI-007／AI-A07 | P3 | HTTP 探索、驗證、分頁、呼叫、核准結果。A、B 同登入可用，移除 A 不影響 B。驗證錯誤受眾、固定 owner 不擴權、DCR 關閉。沿用 OP-A06、OP-A07 |
| AI-008／AI-A08 | P3 | HTTP 與 stdio 雙向互通。驗缺身分、同名工具、Schema 替換、取消、限制目的地、憑證隔離、錯誤遮罩及程序回收 |
| AI-009／AI-A09 | P4 | Decision 正常、拒絕、截斷、nullable、非法型別及取消。失敗無有效決策且無業務副作用 |
| AI-010／AI-A10 | P4 | 兩種壓縮後續接。保存未完成呼叫配對。壓縮失敗保留原版，過期寫回、撤權、換模型及 A→B→A 不混用上下文 |
| AI-011／AI-A11 | P5 | 多工具中途暫停、重啟、取消與超限。外部等待無活動業務 UOW，完成者不重做，未知者待對帳。串流晚到不寫錯對話 |
| AI-012／AI-A12 | P6 | 同範本建立兩個 Workspace。覆寫 false、重新啟用、清除、Config／Global 回退、無父企業、權威故障與舊快取。只更新目標實例，不授權、不洩密 |
| AI-013／AI-A13 | P6 | 持久化 Adapter 在 PostgreSQL、MySQL、SQLite 驗首裝、歷史升級、錯 owner、同 ID、條件更新與回滾。PostgreSQL 另驗應用角色及 FORCE RLS |
| AI-014／AI-A14 | P6 | 三種 Profile、既有消費者、子模組、文件範例與發布清單一致。確認時鐘可替換、停機、遮罩、未完成工作及移除選配模組的限制 |

### 10.1 跨模組不變量與故障判準

擬議契約版本 v1，狀態 Planned。表中第一個模組為維護責任歸屬。相依與適用環境見 §2、§8，失敗與恢復見 §5。P0 將各項對應至工程品質規範 §3.2 的登錄欄位及證據位置。既有缺陷須引用可查紀錄，新增缺陷補上能重現的反例。

| 不變量／主責 | 生效時點與禁止結果 | 獨立判定依據 |
|---|---|---|
| INV-AI-001 · AITools | 新操作准入並重驗後才可執行，舊清單與委派不能擴權 | AI-A02–AI-A04、AI-A07。以實際業務呼叫次數及 owner 判定 |
| INV-AI-002 · AITools | 認領以條件更新成功為界，業務成功以根交易提交為界。禁止將兩者混為一次提交 | AI-A05–AI-A06。以競爭勝者數、原操作識別及提交後獨立查詢判定 |
| INV-AI-003 · Agent | 上下文按原對話版本條件寫回，禁止跨 owner、遺失配對及過期覆寫 | AI-A10–AI-A11。比較兩份歷史、續接輸入、事件順序及實際派送數 |
| INV-AI-004 · Workspace | 版本更新提交後，過期設定不得放行。父層不能讀取子層內容 | AI-A12–AI-A13。停用快取失效通知後以權威讀取及另一 owner 對照 |
| INV-AI-005 · MCP | 派送前確認目的地與工具來源。舊認領、重導及同名工具不得改變接收者 | AI-A07–AI-A08。依接收端身分、實際請求數及資源關閉紀錄判定 |

### 10.2 品質與交付

依框架工程品質規範和 `tests/quality/standard.json` 執行 T1–T7。整體手寫 production statement 覆蓋率至少 92%，每個受管 production package 至少 90%，以原始計數判定。納入 Schema 與協定解碼 Fuzz、對抗式負向案例、屏障併發、Linux race、故障注入、真三庫、ArchGuard、獨立消費者、E2E 及 Benchmark 冒煙。

**證據歸屬**　tenant-only、organization-enabled、replacement contract 分開留存。證據綁定同一提交、工具鏈、依賴版本、Profile、組態與 seed。併發以屏障控制順序，程序中斷以持久狀態核對。既有案例與新案例累積回歸，適用案例跳過不算通過。Windows、Linux 及遠端 CI 依現有程序執行。未有同版完整證據不標 Verified。

**子模組與文件**　新增 Go 子模組必須納入 `tests/quality/standard.json` 的 `optional_submodules`、各自的建置及 CI、ArchGuard、依賴授權盤點、版本一致性與 release manifest。根目錄的 `./...` 不足以覆蓋巢狀 module。以獨立消費模組確認公開 import 與依賴可用，禁止 production 匯入 examples。同步 README、三語系 Docusaurus、可編譯範例及操作手冊。發行版本與發布動作依現有版本政策另行管理。

### 10.3 建議預設與取捨

**工具公開與設定**　建議顯式註冊後可供內部 Agent 選用，另行明示才對外 MCP 公開。Workspace 採選配，以便單獨使用 MCP 或 Decision。第 6 節的待核准結果格式同為提案。

**供應商與維護成本**　建議使用 [OpenAI Go SDK](https://github.com/openai/openai-go) 和 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk)，由 panGOlin 維護工具、授權、調度及恢復。這可沿用現有 DI 與 Scope，代價是框架須自行維護狀態轉移、故障處理及供應商轉接。

## 11. 既有驗證結果與適用範圍

**證據界線**　下列是評估階段的既有觀察。計畫修訂只核對規範與原始碼。新增的 HTTP 描述入口、`toolhttp.AsTool`、跨節點恢復、Workspace 儲存及 SDK 完整整合均未交付。第 3 節的 API 為設計示意，不能當成現版可編譯範例。

**審查依據**　裝配見 `kernel/module/README.md`、`kernel/runtime/root.go` 與 `kernel/runtime/host.go`。HTTP 及交易見 `transport/http/endpoints.go`、`application/runner.go`、`application/authorized.go` 與 `persistence/idempotency/store.go`。授權及繼承見 `security/scope/registry.go`、`security/policy/policy.go`、`modules/oidcserver/mcp.go` 與 `platform/settings/settings.go`。

**身分與 Scope**　開發基線為 panGOlin `0.9.0-dev`（`f0f1dba`）。多組織 HTTP 案例使用未固定單一 owner 的使用者授權。原本已限定 owner 的憑證保留其限制。組織清單工具和特定參數名稱均非框架前提。

**HTTP 整合**　Go 1.27.5、SQLite 3.54.1、MCP Go SDK v1.9.1。既有案例可在倉庫根目錄以以下命令重現。

```sh
go -C modules/oidcserver test -count=1 -run '^(TestUC_OP_01_ProviderLifecycle|TestOwnerAcrossNodes)$' .
```

另以暫時的 Go overlay 在同一登入工作階段接入 OIDC、Organization Store、Scope Registry 與記憶體授權資料的 GrantAuthorizer。當時的 overlay 已清除，下列延伸案例未收錄於上述命令。

同一個動態註冊的 Client、同一登入工作階段逐次呼叫測試工具。A、B 成功。未指定組織、非會員的 C 被拒絕。對 A 明確拒絕權限或移除會員資格時，A 失敗而 B 保持成功。重新加入 A 且具有操作權限後可再存取。此測試確認 HTTP 授權接線可行，未驗證完整工具目錄、寫入核准或 stdio。

**先前驗證**。在 `1cad79b` 以 Go 1.27.4 與 `openai-go/v4 v4.12.0` 搭配模擬回應驗證了 A、B 切換時的請求隔離。尚未驗證實際模型的壓縮效果。
