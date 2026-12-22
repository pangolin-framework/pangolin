# panGOlin-framework｜Middleware 與 Options 實作計畫

**狀態為 Planned。** 基準為 [VERSION](../VERSION) 0.9.0-dev、f0f1dba277991822bed9336792762b0c4f4630ad。本文是規劃，新增 API 名稱均為提案。[隔離實驗](../_probe/README.md) 和本文末的逐項對照說明目前證據。沒有變更正式 API、模組、資料表或已發布契約。

## 審查結論

**首版決策**　官方 Middleware 靜態順序分析納入首版，只在能判定衝突時警告。宿主保有 Use 的完整控制權。受保護入口的三個安全步驟建議保留既有順序。詳細取捨見第一節，逐模組實測見第三節。

**採選配組裝，15 個既有模組強制遷移數為 0。** 宿主可單獨採用原生 HTTP 鏈、Root 的強型別啟動設定，或同時使用兩者。預設不掛任何中介，不掃描或重綁既有 Config。既有服務直接建構、函式選項、http.Handler、舊 Host.Start 與 Root 啟動入口全部保留。

- **9 個模組有 HTTP 包裝對照。** 只加讀取 Options 的中介時，所測狀態碼及八類標頭分布相同。額外開啟代理解析、預設安全標頭與遙測後，objecttags、objectversioning、oidcserver、realtime、serialnumber 共 5 個模組有安全標頭差異。identity、organization、sharelink、webhook 這 4 個既有管理入口已自行套用 Admin 安全標頭，所測分布維持原狀。另 6 個模組有套件回歸，未直接包裝 HTTP 入口。數量反映本次樣本，宿主自行掛載的路由也會受其全域鏈影響。
- **Options 的正式整合點只有 Root。** 在 [StartRoot](../kernel/runtime/root.go) 的 readerWithDefaults 成功後、comp.seal 前完成一次綁定與驗證。保留 [app.Run](../kernel/app/app.go) 的來源合併、StartupChecks 及舊 constructor。realtime、oidcserver 兩個已有 Root Configure 的模組各以 overlay 實測加入私有設定與消費者，其餘模組維持原設定入口。
- **依賴方向固定。** transport/http 接受原生函式與 module 的公開組裝能力，不反向 import platform、業務模組或宿主。kernel/options 只依賴既有 module、config 與標準庫。runtime 負責執行設定階段，無須知道具體 T。具體政策、設定欄位和外掛排序由宿主與 owner 決定。首版沒有新增第三方執行期依賴。

## 一、HTTP 組裝與生命週期

### Use 的決定權與順序

**只有宿主決定是否呼叫 Use、掛在哪一層，以及呼叫次序。** 模組可提供原生函式、工廠與 DI 服務。載入模組、註冊服務、設定 Options 或建置 Application 都不得代替宿主呼叫 Use。BindService 只準備綁定，宿主明確呼叫回傳的註冊函式時才在該位置加入鏈。不得按模組相依圖、優先級或型別排序，也不自動補入、去重、跳過特定路徑或替換中介。原 Handler 內建的行為與 ServerParticipant 的接入管理仍由原入口負責。

同一條鏈先註冊先進入，呼叫 next 後反序返回。A、B、C 依序註冊時，若 B 短路，C 與終端都不執行，控制權回到 A。跨層依包裝關係執行。先呼叫 group.Use(B)，再呼叫 app.Use(A)，匹配該群組時仍是 A → B。Handle 宣告路由，不是截斷全域鏈的操作。此行為見[順序與短路案例](../_probe/http_test.go)。

順序語意參照 ASP.NET Core 的[中介順序](https://learn.microsoft.com/en-us/aspnet/core/fundamentals/middleware/?view=aspnetcore-10.0#middleware-order)。群組層次參考其[路由群組的端點篩選器](https://learn.microsoft.com/en-us/aspnet/core/fundamentals/minimal-apis/route-handlers?view=aspnetcore-10.0#route-groups)。panGOlin 不採用 Minimal API [按條件自動加入中介](https://learn.microsoft.com/en-us/aspnet/core/fundamentals/minimal-apis/middleware?view=aspnetcore-10.0) 的行為。

**防呆範圍**　Build 只拒絕能確定的組裝錯誤。官方文件逐項列出所需的前置資料、適用層級、錯序後果與最小範例，並說明短路後哪些中介不會執行。任意 Go 函式的用途無法由簽章判定，首版不依函式名、反射或執行探測推算相依關係。既有 Endpoint 必要授權與交易保護持續生效。

### 首版交付官方 Middleware 順序警告

**只提示能由靜態資料證明的順序衝突。** 這是開發工具功能。啟動、Build、路由組裝和請求期間都不執行分析。宿主決定是否執行檢查、是否調整程式。每則警告提供規則、消費端檔案與行號、生產端位置、所屬鏈、缺少的資料與可能結果，不附自動修正，不變更 AST、註冊次數、執行次序或 CI 結果。既有建構、授權與 DI 的硬性錯誤照舊。

**整合位置**　沿用 [tools/archguard](../tools/archguard/README.md) 的標準庫做法，以獨立診斷入口提供順序分析。與 `archguard.Check` 的 Violation 分流。[生成專案](../internal/scaffold/agents_template.go) 對每個 Violation 呼叫 t.Errorf，若混在一起會讓警告阻斷測試。順序警告單獨出現時程序結束碼為 0，無須加豁免註解，不掛成必要的 go vet 或發布 Gate。解析失敗、型別資訊不足可另列「未分析」及原因，不能算成順序衝突或無風險證明。保留原有建置工具對真實編譯錯誤的處理。

**辨識條件**　使用 go/ast、[go/types 的 Uses 與 Selections](https://pkg.go.dev/go/types#Info) 和套件匯出資料，按完整套件、符號與接收者辨識。沿用[現有型別載入方式](../tools/archguard/vo.go)，不依賴 import 別名或文字匹配。支援已知的官方套件及可由框架範本確認的本地套件位置。只處理可追溯至同一個 Application、同一條有效路由鏈的直接呼叫和單次賦值。允許標準的出錯即返回分支。先展開全域、父群組、子群組、路由的實際進入順序，再比對同層註冊順序。只在已知入口未提供該資料、消費者必需該資料、唯一提供者確定在其後，且沒有更早的有效來源時警告。

| 首版規則 | 可判定的反例 | 警告內容 |
|---|---|---|
| IP 限流早於 ClientMiddleware | 可追到同一個 [NewEngine](../platform/ratelimit/engine.go) 的固定預設規則含 DimensionIP，先掛 [ratelimit.Middleware](../platform/ratelimit/http.go)，再掛 [ClientMiddleware](../transport/http/proxy.go)。 | 限流讀取 ClientInfo 時尚無來源 IP，該 IP 規則會略過，其他有效規則仍可執行。 |
| Feature 要求早於內部可信 Scope | 在封閉可辨的內部鏈，先掛 [RequireFeatureMiddleware](../platform/features/editions.go)，後掛成功時必綁定 Scope 的 [propagation.Middleware](../transport/http/propagation/propagation.go)。須能確認有效 evaluator、必要標頭模式與可信 binder。 | 功能檢查在取得 Scope 前已拒絕，請確認內部入口的信任邊界與順序。這項建議不適用公開端點。 |

**不發警告的情況**　只有全域規則的限流器、只有可能依賴代理的 HSTS、可在沒有租戶時正常協商語言的 i18n、允許缺少標頭的 propagation、不同分支或兄弟群組、已有較早提供者、缺少可辨識的提供者、重複掛載本身、動態 Options、未知第三方函式、跨函式組裝無法追蹤、接收者逸出或既有外層可能已安裝資料。無法證明就略過該判斷。禁止把 Endpoint 內部回呼視為外層已執行的中介。預設不輸出要求重新排序的泛用提示。

**交付驗收**　兩個確定反例各有一則可定位警告。正確次序、先登記子群組後登記父層提供者與上述不確定案例不得誤報。警告不改 handler、Go 檔案、回應或既有檢查結果。既有的重複模式、缺少必要 Port 等錯誤不能被降為警告。首版不提供自動修正、優先權欄位或排序模式。參考 ASP.NET Core 的 [ASP0001 診斷](https://learn.microsoft.com/en-us/aspnet/core/diagnostics/asp0001?view=aspnetcore-10.0)，實際規則以 panGOlin 的資料依賴為準。

### 分開保留原入口與建立新路由

| 使用情境 | 建議契約 | 行為 |
|---|---|---|
| 既有 Handler、完整 mux、VersionedRouter、協定伺服器 | NewApplication、Use、BuildAround(existing) | 直接包住既有終端，不新增 ServeMux、路徑清理、StripPrefix 或第二份 API 版本／OpenAPI 註冊。只允許全域 Use，拒絕 nil 終端、混用自建路由或未套用的群組設定。 |
| 新路由 | NewApplication、Use、Group、Handle、Build | Handle 接受完整 Go ServeMux pattern、http.Handler 和零或多個原生中介。Group 僅繼承中介，不拼接路徑。需要版本中繼資料時繼續使用既有 VersionedRouter。 |
| 需要 Operation 服務 | 模組 Configure 內 BindService／BindHandler，Start 內建立帶作用域的 Application | 用 constructor 宣告相依，由 Seal 檢查。一般 Handler 與純函式不用註冊 DI。 |

Use 接受 `func(http.Handler) http.Handler`，便於直接傳入第三方函式與方法值。建構會失敗的中介先處理 error 再 Use。註冊循 Go 既有的 error 回傳風格。Build 與 BuildAround 都回傳 `(http.Handler, error)`。單執行緒組裝後才發布，完成的 Handler 可併發使用。所有註冊只在封存前有效，由根節點建置一次。nil、typed nil、非法模式、模式衝突、中介產生 nil、重複建置或封存後修改均須拒絕，失敗不發布半成品。建置錯誤提供可辨別類別和安全的註冊位置，重建用新實例。外掛自行管理的資源由原 owner 回收。

Build 依封存時的清單組裝，較晚的同層 Use 也涵蓋先前註冊的路由。全域函式建一次，群組函式依路由套用。全域 → 外群組 → 內群組 → 單一路由 → Handler，同層先註冊先進入，返回反序。全域可見未命中及方法不符，群組及路由中介只在匹配後生效。BuildAround 的 404、405、重新導向與路徑參數仍由原終端掌握。

以下為提案呼叫片段。第一段保留既有路由。第二段是獨立的新入口，command 已由 CommandEndpoint 建立。兩段都只在啟動期執行。

~~~go
a := pghttp.NewApplication()
if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil { return err }
h, err := a.BuildAround(existing)
if err != nil { return err }
~~~

~~~go
a := pghttp.NewApplication()
if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil { return err }
api := a.Group()
if err := api.Use(pghttp.SecurityHeaders(headers)); err != nil { return err }
if err := api.Handle("POST /books", command, metrics); err != nil { return err }
h, err := a.Build()
if err != nil { return err }
~~~

### Admission、停機與交易

1. 在模組 Start 以原始 rt 呼叫 `runtime.RegisterParticipant(rt, participant)` 並檢查 error，限 Start 有效期。也可由宿主經 app.Participants 登記同一責任，兩處擇一。用 [ServerParticipant](../transport/http/server.go) 的 Wrap 包住最外層一次，設好 server.Handler 後 Attach(server)。若原入口已有 Wrap，僅替換內層。保留 listener、WorkGroup 和各資源唯一的關閉責任。
2. Wrap 管理 admission 與 drain，並不檢查 Ready。保留宿主的就緒門檻，可於 app.OnReady 放行。失敗的 Start 自行清理尚未移交的資源，Host 處理已登記的 participant，再反序停止已成功啟動的模組。正常停機先退 Ready，以同一預算先對所有 participant 執行 Quiesce 停止接入與認領，再依序 Drain。任一步回錯或超時，Host 都會 Cancel，改以清理預算再 Drain 一次，最後反序清理。拒收維持 503、SERVICE_DRAINING 和 Retry-After。長連線另由 Gateway 等原 owner 管理。
3. 一般寫入依 [Pipeline](../transport/http/pipeline.go) 和 [Endpoints](../transport/http/endpoints.go) 保留 Trace／Timeout → 憑證驗證 → Tenant → Scope 授權 → Entry → 有界讀取與 Decode／Validate → UOW → Resource Policy → Work → 確認 Commit → 序列化與 2xx。204 不需序列化。回滾、提交未知與未確認結果均不得提前送 2xx。提交後失敗保留操作識別、已提交語意及冪等查詢能力。
4. 原生中介須同步呼叫 next 至多一次，短路時負責回應。不得先寫成功狀態、Flush、重入或重試命令。已送出的 200 不能靠內層 403 修正。組裝器不包裝 ResponseWriter，不改 body、錯誤格式或 panic 策略。請求期間的 DI 解析錯誤沿用 pghttp.WriteError 與安全的 Problem Details。第三方中介若自行包裝 writer，須保留終端要求的串流、升級與取消能力。禁止信任轉送標頭來繞過授權。

### 共用能力放置與衝突

| 入口 | 規則 |
|---|---|
| ClientMiddleware、SecurityHeaders | 可信代理由 NewClientResolver 明示。先建立 ClientInfo 再判斷轉送 HTTPS、來源 IP。SecurityHeaders 使用 Header.Set，內層對同名欄位可覆寫外層。保留 Admin 的 no-store、no-referrer，避免重複設定。OIDC 與互動頁不預設承接全域 CSP。 |
| Telemetry.HTTP、第三方 RequestID | 遙測建立 OperationID 並寫 X-Request-ID，Pipeline／Endpoints 另在複製請求上建立識別。明定由宿主負責回應識別，避免重複追蹤，不能假定這些 ID 相等。保留 Health 與原探針路徑。 |
| Pipeline 與 Endpoint | Pipeline 使用 Entry、Decode、ResourcePolicy。Endpoint 至少提供 WithPermission 或 WithEntry，前者需要 Authorize，同時使用先權限再 Entry。Command 可在 UOW 內先 WithResourcePolicy 再 WithResourceCheck。Query 拒絕 body、冪等標頭選項及 WithResourcePolicy，保留唯讀 UOW 內的 WithResourceCheck。相同 option 多次設定可能覆寫，複數檢查由單一 callback 明確串接。 |
| 外層與驗證後政策 | 外層讀不到內層才安裝的身分或 binding。WithEntry 只回 error，無法往下傳新 context 或寫回應標頭。可信 binding 後才需要的規則由 Entry 呼叫服務，資源檢查留在交易內。需要新 context 的操作在已認證的業務入口明示傳入。 |
| 限流、功能、語系 | ClientMiddleware 在 IP 限流前。無 binding 的租戶規則實測兩次 204，有 binding 才得到 204、429。維持限流後端失敗 503、Retry-After、RateLimit 回應，不能把只回 error 的 Entry 當完整 HTTP 限流器。RequireFeatureMiddleware 只放在已有可信情境的入口，否則以 Entry 呼叫 RequireFeature 並明確映射拒絕。i18n 外層可協商語言，租戶時區依有效 binding 解析。 |
| propagation、OIDC、串流 | propagation.Middleware 建構可失敗，只限指定內部路徑。維持其簽章、缺值及拒絕規則。OIDC 保留 TLS、協定錯誤、自主管理交易。SignalR 保留連線與操作的不同生命週期。匿名、探針、協定入口不強加應用層認證、Problem Details 或全域 UOW。 |

### Authenticate、ResolveTenant、ResolveScope 的拆分評估

**建議保留三個可替換回呼，受保護入口固定執行順序。** 使用者選擇驗證器、憑證來源、租戶解析與 Scope Provider，並控制外部 Use 鏈。首版不把三個必要步驟改成可漏掛、可任意換序的全域中介。這項建議適用受保護的 Pipeline／Endpoints。匿名與特殊協定入口沿用自己的契約。以下是本次架構評估，未新增產品 API。

[ASP.NET Core 的驗證中介](https://learn.microsoft.com/en-us/aspnet/core/security/authentication/?view=aspnetcore-10.0) 可透過 UseAuthentication 加入。依 [ASP.NET Core 10 的實作](https://github.com/dotnet/aspnetcore/blob/v10.0.0/src/Security/Authentication/Core/src/AuthenticationMiddleware.cs)，特殊 scheme 可直接處理請求，一般流程在取得 Principal 時安裝身分，沒有 Principal 也可能繼續呼叫 next。是否必須登入另由端點政策決定。panGOlin 的 [API-002 與 §3.1](panGOlin-framework_實作規範書.md#s-3.1) 對受保護入口已要求先驗證，再確認 Tenant 與資源 Scope，之後才進入入口授權。這些動作無法靠調整 Use 的先後來互換。

| 方案 | 可獲得的能力 | 架構代價與判斷 |
|---|---|---|
| 保留現有回呼，由 Pipeline／Endpoints 統一調度 | 各端點可換憑證、驗證器及兩個 Resolver，維持直接 ServeHTTP。 | **首版建議。** 保留建構期缺漏檢查、單次驗證、每路由 timeout 及原有錯誤回報。外層無法讀到稍後才建立的 binding。 |
| 三個獨立 Use，既有端點仍驗證 | 純 Handler 可在終端前取用身分。 | 同一路徑會走兩套驗證及授權查詢，重複讀取憑證或消耗一次性狀態。不應疊在舊入口。 |
| 三個獨立 Use，移除既有端點驗證 | 能於各步之間插入第三方函式。 | 改變必要 Port 與直接呼叫 Handler 的保證。若以 context 已有值就略過，無法確認此路由的身分來源、租戶提示與授權邊界。只靠靜態警告不能承擔這項責任。 |
| 一個固定順序的受保護子鏈，僅供新入口明確選配 | 可在可信 Scope 之後執行需要 ResponseWriter 的原生中介。 | 若未來需要，必須匹配路由後才執行，使用專用終端、同一個安全邊界與單一驗證責任者，保留直接呼叫時拒絕未完成流程的保證。此為比較方案，首版不新增。 |

#### 真正的依賴與失敗邊界

1. **先匹配路由。** [新組裝器原型](../_probe/web/web.go) 將全域 Use 放在 mux 外面。此時內層 mux 尚未填入 PathValue，內層路由選定的 CredentialExtractor、WithTimeout 或匿名政策也尚未套用。若把驗證外移到這裡，可能漏看路徑與標頭衝突，將匿名、404、405 或預檢請求提前拒絕。群組雖在匹配後執行，仍不能取代 Endpoint 自身的安全契約。
2. **Authenticate。** [Pipeline](../transport/http/pipeline.go) 與 [Endpoints](../transport/http/endpoints.go) 均要求 Authenticate、AuthenticateCredential 恰選一個，兩個 Resolver 都不可為 nil。前者只收 Bearer，後者搭配 [CredentialExtractor](../transport/http/credentials.go) 支援其他憑證。維持缺值、重複、多種憑證衝突和非法輸入的拒絕行為。[identity.Pipeline](../security/identity/pipeline.go) 只在完成驗證後安裝可信身分。Challenge、Pending 不得繼續解析租戶或執行業務。
3. **ResolveTenant。** [tenancy.Resolver](../tenancy/resolver.go) 從可信身分核對租戶、路徑與標頭提示，再查目前成員資格與修訂版。未驗證的 hint 不得作為授權依據。[SingleTenantResolvers](../transport/http/single_tenant.go) 仍須拒絕外來或重複提示，單租戶不代表可省略此步。
4. **ResolveScope。** [Registry.Bind](../security/scope/registry.go) 按 kind 選 Provider，核對 Principal、Tenant、ScopeRef 與有效修訂版。執行身分切換時，[Impersonate](../security/identity/impersonation.go) 清掉舊 binding 與已登記的租戶情境，必須重新建立可信關聯。不得用自行建立的 context 布林值、DI scope 或 DTO 代表已授權。
5. **授權與交易。** WithPermission、WithEntry 使用可信 binding。需要 tenant／user 的功能檢查或限流判斷可在這裡呼叫服務。WithEntry 無法把新 context 或 Retry-After 等標頭傳給後續流程，完整 HTTP 行為仍需由合適的已驗證入口負責。保留 [UOW Manager](../persistence/uow/manager.go) 建立新根 UOW 時的 [scope.Admit](../security/scope/tenant.go) 權限更新，這次重查不能當成重複驗證刪除。資源授權仍在同一 UOW 內，保留直接呼叫 Use Case 的授權。
6. **失敗處理。** 沿用原有的 Request ID、timeout、recover、Rejected、Problem Details 及短路位置。每步把衍生 context 交給下一步，拒絕時保留已建立的可信情境供原安全事件使用。外層不重做驗證，不重複記錄同一次拒絕。不可在業務交易開始後才補入口授權。

#### 對十五個模組、共用能力與宿主的影響

| 範圍 | 目前接點與拆分風險 | 保留方式 |
|---|---|---|
| organization | [HTTP 入口](../modules/organization/transport/http/handler.go) 直接檢查三步並呼叫 NewPipeline。若移除必要回呼，會影響 Options、路由權限及生成的組織 Profile。 | 保留現有 Handler 選擇驗證器、轉交三步、按動作授權與拒絕處理。 |
| identity、oidcserver | 登入、MFA、上游回呼、授權及 token 等入口有各自的身分階段。全域強制登入可能阻斷建立身分的流程。 | 公開、互動、管理與協定路由依原政策分開。保留代理身分稽核、TLS、協定回應與自管 UOW。 |
| apikey、deviceauth、pubkeyauth | [API Key](../modules/apikey/apikey.go) 驗證會更新使用紀錄，[裝置請求](../modules/deviceauth/deviceauth.go) 有 nonce 機制，[公鑰驗證](../modules/pubkeyauth/pubkeyauth.go) 消耗 challenge。重驗可能重複副作用或被判重播。 | 由對應入口驗一次，保留建立者授權、撤銷檢查、原始輸入與拒絕碼，不全域強制 Bearer。 |
| realtime | [Hub](../modules/realtime/hub.go) 在協商、升級與 session 操作有不同的驗證及 Scope 需求。 | 保留 SignalR 路徑、Origin、預檢與連線中重新驗證。一次 HTTP 身分不得替代長連線期間的存取檢查。 |
| objecttags、objectversioning、serialnumber、webhook | 服務會讀取 scope.Current，部分入口另要求權限。缺少或綁錯 scope 會影響可見性、資源版本、編號設定與訂閱。 | 由受保護路由提供正確情境，服務仍檢查權限與資源歸屬。Webhook 外送不繼承入站請求。 |
| sharelink | 管理操作需可信情境，[兌換](../modules/sharelink/sharelink.go) 可依設定允許匿名。 | 不在整個 mux 前強制三步，維持原 token、配額及匿名判定。 |
| accountimport、processmanager、workflow | 這些模組的服務、流程與批次操作不能依賴 HTTP middleware 才具備授權。 | 保留原操作邊界，工作與事件入口按目前服務身分重新授權。 |
| audit、settings、features、policy、ratelimit、i18n | 管理端依賴可信 binding 或 policy。限流無對應維度可略過，功能判斷可拒絕，語言協商可先做，租戶時區則看當時的 binding。 | IP 限流與語言協商可放外層。租戶判斷在已有 binding 的位置，動態設定不進啟動 Options。 |
| propagation、事件、Jobs、資料層 | [內部傳播](../transport/http/propagation/propagation.go) 自行驗證服務身分與 Scope。Job、Consumer 不經 app.Use。UOW 與資料存取仍須依可信情境隔離。 | 不疊加一般使用者驗證，不跨操作沿用舊 context，不下放資料層隔離責任。 |
| 生成器、範例、DI 與兩種 Profile | [共用範本](../internal/scaffold/assets/common/internal/app/app.go.tmpl) 建立 Endpoints，[組織範本](../internal/scaffold/assets/organization-enabled/foundation/profile.go.tmpl) 傳入三步，[Bookstore](../examples/bookstore/transport/http/books.go) 有自己的驗證與綁定。 | 不改原 constructor 或生成專案必要欄位。tenant-only 不反向依賴 organization，organization-enabled 不降級。保留 tenant 與 scope 的能力檢查，DI 只負責提供服務。 |

**證據界線**　這次針對既有實作、生成範本、既有測試輸出與隔離包裝結果交叉核對。尚未實作三個可任意排序的新中介或新分析器，表內拆分後果是依賴與契約分析。設定錯序、遺漏認證與真正繞過授權是不同情形，本文未聲稱已實測繞過。正式責任仍以 TEN-001／A08、SEC-002／A13、API-001／A14、API-002／A48、SCP-001／A73、SCP-002／A74、ORG-001／A82 為準。

### DI 的組裝與邊界

沿用 [module 的註冊與解析慣例](../kernel/module/README.md)。使用套件泛型函式、型別化 constructor 與 error，Service 僅需提供 `Wrap(http.Handler) http.Handler`。首版不公開裸 UseService[T]。原型中缺少服務時，裸解析直到請求才回 500，改用 [BindService／BindHandler](../_probe/web/bind.go) 則由 Seal 偵測缺漏。每一 owner、型別和用途註冊一次，回傳的套用函式可重用，不可攜至其他 owner 或 Host。Owner 型別參數用來區分 adapter，權限由有效 Builder 與該 owner 的 Runtime 決定。

~~~go
// HTTPModule 的私有欄位 useAudit 為 func(*pghttp.Application) error
func (m *HTTPModule) Configure(b module.RootBuilder) error {
    if err := module.AddOperation(b.Services(), NewAudit); err != nil { return err }
    use, err := pghttp.BindService[HTTPModule, *Audit](b)
    if err != nil { return err }
    m.useAudit = use
    return nil
}

// 同一模組 Start 中的組裝片段
a, err := pghttp.NewApplicationWithRuntime(rt)
if err != nil { return err }
if err := m.useAudit(a); err != nil { return err }
h, err := a.BuildAround(existing)
if err != nil { return err }
~~~

- DI 中介在 Start 只取用該模組的 `rt.OpenScope` 方法值，拒絕無效 Runtime，不持有註冊器或全域容器。原型使用過渡 API `module.OpenScope(ctx, rt.Services())`，Root 下 [Runtime.OpenScope](../kernel/runtime/host.go) 委派到同一條受限路徑。舊 Host.Start 不自動切換到 Root DI。
- 使用 DI 的樹在 admission 後為每個請求開一個 Operation scope，包含全域短路與未命中。透過私有 ambient.Var 在同一條 context 鏈傳遞，使用 module.Resolve[T]。僅同一 owner 的顯式綁定中介與 BindHandler 共用。BuildAround 內原 Handler 不會自動取得 scope，自行開 scope 的舊入口不做隱式合併。長連線、健康探針可使用獨立純 HTTP 鏈。
- constructor 宣告相依，不注入 raw Container 或萬用 Resolver。跨 owner 只經具名模組直接依賴與公開契約，私有別名留在原 owner。Operation 不能被 Singleton 持有。DI scope、授權 ScopeRef、UOW 相互獨立。
- 建立失敗不得進入終端。已建立的 scope 於短路、取消、解析錯誤、正常返回和 panic 均 defer Close。使用不受請求取消影響的清理 context，沿用 DI 的有界等待。Close 返回後釋放 admission，遇到超時不可假定非同步清理已完成。清理失敗保留安全診斷，不覆寫主要錯誤或已提交回應。

## 二、Options 的公開行為

採 `kernel/options` 的 `Add[T](b, Spec[T]) error`、`Configure[T] func(*T) error` 和具象 `Options[T].Value() T`。Bind、Validate、Clone、Defaults 為 Spec 的函式欄位。沿用 Go 的型別化參數和明確錯誤回傳。每個 Root 只註冊一份未命名的 Options[T]，預設私有。Reader.Lookup 區分缺值、空字串和非法輸入，不做 struct tag 掃描或重新讀取環境。

宿主範例用既有 [module.Of](../kernel/module/root_types.go) 宣告 Type 依賴，app.Roots 供應已設定的實例。只有實例沒有相依邊時，不會取得跨模組權限。

~~~go
func (*Host) DependsOn() []module.Ref {
    return []module.Ref{module.Of[quota.Module]()}
}

// main.go 的 run 函式內
limits := &quota.Module{ConfigureDefaults: []options.Configure[quota.Config]{
    func(v *quota.Config) error { v.Limit = 60; return nil },
}}
return app.Run(ctx, &Host{}, app.Roots(limits), app.Sources(file, env, cli))
~~~

模組擁有純設定型別、預設、欄位對應、驗證與複製。下例舊建構式 NewLimiter(Config) 維持原簽章。若原本的 Config 同時包含 Store、callback 或其他相依，另定純值型別，只在 constructor 內與注入的服務合併。模組無須 import main。

~~~go
type Module struct {
    ConfigureDefaults []options.Configure[Config]
}

func (m *Module) Configure(b module.RootBuilder) error {
    err := options.Add(b, options.Spec[Config]{
        Defaults: DefaultConfig, Configure: m.ConfigureDefaults,
        Bind: bindConfig, Validate: validateConfig, Clone: cloneConfig,
    })
    if err != nil { return err }
    return module.AddSingleton(b.Services(), func(o options.Options[Config]) (*Limiter, error) {
        return NewLimiter(o.Value())
    })
}
~~~

- **優先序**　型別初值 → 依傳入順序套用宿主委派 → 只綁定 Reader 裡存在的 key → 驗證 → 複製封存。Reader 維持 `SetDefault < defaults < file < environment < cli`。app.Run 在 defaults 層合併內建值與宿主 defaults，宿主後給的同名值勝。模組重複 SetDefault 會失敗。Loader 拒絕任何重複的來源名稱，僅 app.Run 先合併多份 defaults。若同鍵已存在任何 Reader 層，即使只有 SetDefault 也會蓋過委派。建議同一設定只保留一處預設，需兼容既有 Reader 消費者時讓該 key 走既有來源。Options 不回寫 Reader。Reader 沒有來源資訊，不能在綁定後推斷哪個值來自 CLI。
- **註冊生命週期**　Root 驗圖、全部 PreConfigure、全部 Configure、全部 PostConfigure。Add 在本模組有效 hook 內註冊普通 Singleton constructor 和 reader-only 回呼。以可選能力擴充具體 builder，保留公開 RootBuilder、runtime.Options 和 Host.Start。hook 返回即撤銷註冊權限，延後的回呼只能使用 Reader，各 Host 獨立，不建立全域表。建立 Reader 並完成核心規則後依序處理回呼，錯誤立即中止。Seal 會立即建立 Singleton，等到 StartupChecks 才綁定會錯過建構式。物化成功後才 Seal、跑 StartupChecks、檢查 scope kinds、Start、Ready。停機隨容器釋放，不註冊 watcher。
- **註冊失敗**　原型使用具體 builder 的 OnConfig 能力。正式介面由 options.Add 代為檢查，無此能力、過期、缺必填函式或註冊失敗均回錯，呼叫方立即向上傳回，中止該次組裝。禁止在註冊期取用 Resolver。物化按註冊順序同步執行，每次開始前檢查取消，回呼不得取得外部資源或保留可修改的設定指標。若設定與 DI 圖同時無效，設定錯誤可能先於 Seal 的相依錯誤出現。
- **可變性**　Defaults 每次建立新值。Configure 清單在註冊時複製，同一欄位多次指派以最後一次為準。Clone 由型別 owner 提供，在初始、驗證副本、封存和每次 Value 都隔離引用。純值可使用值複製，map、slice、指標及巢狀引用須依型別逐層複製。Clone 必須無副作用且可並行。拒絕必填回呼或委派元素為 nil，空委派清單合法。不得把連線、密鑰服務或其他可釋放資源塞進快照。原型只驗證 map[string]int 和 []string。直接注入 T 適合不可變值。實測 struct 內的 map 和 slice 可被其他解析者改寫，故不自動雙註冊。若既有 DI 確實依賴 T，由模組確認沒有同型 Provider 後自行轉接。
- **權限與替換**　宿主委派只改預設。一般跨模組解析要求 owner 明示匯出及消費方直接依賴。跨 owner 的 Replace 另須已有目標與非空理由。替換可能使原 spec 驗證的值與實際注入值不同。首版不把 Replace 宣稱為已驗證的設定覆寫方式，保留 DI 稽核，覆寫責任屬替換提供者。敏感設定不匯出，也不推定讀取 Reader 即有租戶隔離。
- **錯誤**　以 Err 前綴的錯誤類別供 errors.Is 判斷，以 errors.As 取得安全的 owner、型別、階段及受控欄位代碼。不要串接原值、任意解析錯誤、panic payload 或完整設定。可識別的安全原因用類型化錯誤傳遞。Options 物化失敗時不得進入 Seal、Start 或 Ready。既有自訂 config.Rule 會把錯誤原文拼入訊息，須在來源端只回安全錯誤，不能靠 Options 事後遮罩。密鑰來源沿用現行秘密注入慣例，不能靠 Lookup 查證來源。原型僅檢查錯誤輸出，正式驗收另擷取啟動日誌。
- **與中介結合**　NewAudit 或限流服務可透過 constructor 取得 Options[T]。若 HTTP owner 與設定 owner 不同，由設定 owner 注入私有 Options 並匯出服務，HTTP owner 直接依賴服務契約 owner。避免每個請求重綁設定。依租戶、使用者、組織、版本失效而變化的值走 platform/settings 或 features，保留授權與 Scope 規則。

### 首版邊界

| 能力 | 決定 |
|---|---|
| Add、Bind、Configure、啟動驗證 | 納入。驗證固定啟動執行，即使服務不被解析也應失敗，不另設 ValidateOnStart 開關。 |
| PostConfigure | 排除通用的綁定後寫入。反例中 defaults 與 CLI 各自給 80，後置寫入都改成 90 且通過驗證。保留綁定前 Configure，衍生值由 owner 在 Bind 內計算，已給定的來源值優先。既有模組 PostConfigure 生命週期不變。 |
| Named | 排除新的具名 Options API。實測同型別 a、b 以精確 token 各得到 1、2，只靠 T 的建構式在 Seal 明確失敗。具名 DI 繼續用現有 di.NewKey 與 ResolveKey，模組可用不同設定型別表達固定用途。 |
| Snapshot | 排除每請求重新綁定。兩個 Operation scope 各讀到 80，總共只綁定一次。每次 Value 取得獨立副本，能隔離呼叫端修改，無須另設請求快照服務。 |
| Monitor | 排除熱更新與訂閱。修改來源 map 為 81，原 Host 第二個 scope 仍取 80，新 Host 才讀 81。啟動設定隨 Host 重建，多租戶動態值由 platform/settings 管理。 |

以上結論可由 [四項邊界實驗](../_probe/decisions_test.go) 重現。這些實驗檢驗現有能力與覆寫反例，未新增完整的具名或熱更新產品 API。


## 三、實測影響與證據範圍

### 順序分析與認證邊界的證據

基準 worktree 上執行下列唯讀檢查，確認 Go 1.27.4 標準庫能取得型別資訊，現有 archguard 已使用 go/ast、go/importer、go/types，六個目標套件都成功產生可讀取的匯出資料。這是工具接點的核對，未執行尚未開發的診斷規則。

~~~powershell
$env:GOTOOLCHAIN='go1.27.4'
go doc go/types.Info
go list -mod=readonly -f '{{.ImportPath}} {{join .Imports " "}}' ./tools/archguard ./tools/vogen ./transport/http
go list -mod=readonly -export -f '{{if .Export}}{{.ImportPath}} OK{{end}}' ./transport/http ./transport/http/propagation ./platform/features ./platform/ratelimit ./platform/i18n ./tools/archguard
~~~

從現有 plain-root 與 enabled-root 的 jsonl 逐一核對以下 15 個頂層案例。每個案例在兩組各一筆通過，均已計入下方總數。另有 [TestEnvelope](../_probe/http_test.go) 的 Pipeline、CommandEndpoint 各八條路徑，含外層讀不到內層新 binding 的斷言。這些證據適用現行順序與外加的原生包裝。

| 範圍 | 既有案例 |
|---|---|
| HTTP | TestA48Pipeline、TestEndpointsConstructionValidation、TestCommandAndQueryEndpointsLifecycle、TestPipelineAuthenticatorConfiguration、TestPipelineLegacyAuthenticateRejectsNonBearer、TestSingleTenantDuplicateHeadersFailClosed |
| 信任邊界 | TestA08TenantHints、TestScopeAdmissionGuards、TestImpersonateClearsTenancyIdentityAndScope、TestPropagationHS256AndEdDSARoundTripAndSecurity |
| 模組與特殊入口 | TestCredentialAuthenticationForwardingContract、TestLoginChallenge、TestNegotiateMapsAdmissionErrors、TestAPIKeyCreatorAuthoritySingleEvaluationAndSQLiteMaxOpenOneUOW、TestShareLinkLifecycleHashOnlyAuthQuotaExpiryRevokeAndHTTP |

### 對照方法

Windows amd64、Go 1.27.4。同一基準下比對根模組指定目錄與 6 個獨立 go.mod，涵蓋 modules、platform、kernel、application、domain、events、persistence、observability、security、tenancy、transport。另列的 6 個模組根為 modules/oidcserver、modules/identity/oidc、platform/cache/redis、platform/blob/s3、persistence/bob、persistence/ent。使用 SQLite、PostgreSQL、MySQL、Keycloak、NATS JetStream、Redis 和 RustFS 本機測試環境。依 [driver](../_probe/driver/main.go)、[計數器](../_probe/impact/impact.go)、[套件清單](../_probe/matrix.py) 和 [owner 對照](../_probe/graph.py) 生成 overlay，保留既有斷言。

| 組別 | 實際操作 | 結果 |
|---|---|---|
| plain、enabled | 原版對照 Root overlay。啟用組在各測試行程另起獨立 Host，預設 1、委派 2、CLI 3，驗證後由 DI 注入。選定的 HTTP 呼叫點另經 Use 和新 mux。 | 各 110 個有測試的套件、1,040 個頂層案例、含子測 2,086 筆通過。逐套件測試名稱及出現次數完全相同，具名案例零失敗、零跳過。110 個啟用組主行程各 Start、Ready、Stop 一次。 |
| control、around、stack | control 僅計數。around 以 BuildAround 直接包原終端並由中介讀取 Options。stack 再加 ClientMiddleware、預設 SecurityHeaders 與 Telemetry.HTTP，觀測提供者使用 noop。 | 各 19 個有測試套件、101 個頂層案例、含子測 269 筆通過。18 個套件實際進入包裝鏈，另含 oidcserver/identityadapter 的套件回歸。 |
| graph | 在 realtime 與 oidcserver 真實 Configure 內以 overlay 加入私有 localLimits 與 Singleton，在 Start 檢查值為 3。 | 含 identityadapter 共 3 個套件、52 個頂層案例、含子測 137 筆通過。只證明新增註冊與既有圖能共存，原 Tenants、Hub 等設定沒有改寫。 |

各組互有重疊，不能相加。無具名測試的 modules/oidcserver/database、modules/oidcserver/upstreamoidc、modules/organization/contracts、platform/blob/s3/internal/testkit/fixture 未計入 110。早先 11 套件的 518 筆只屬局部回歸。獨立 Host 共存無法證明每個 constructor 已消費 Options。六個沒有直接包裝數據的模組也可能經宿主自訂端點被呼叫，例如 API Key。這裡沒有把 tests/usecases、整個 tests/integration、瀏覽器渲染或完整發布 Gate 算入套件矩陣。

### HTTP 差異判讀

- driver 在 18 個套件插入 237 個靜態呼叫點。control、enabled、around、stack 每組共記錄 2,336 次包裝呼叫，內層次數相同。9 個業務模組計 1,783 次，9 個共用套件計 553 次。可直接讀到 httptest.ResponseRecorder 的分別為 845、228 次。巢狀呼叫可能重複計入，不能當成獨立用戶請求數。其他 writer 與真實伺服器沿用原斷言。
- control、enabled、around 逐套件呼叫總量、可見狀態碼及八類標頭的值與次數一致。stack 的狀態碼分布仍一致。表中「變 4 項」為 Content-Security-Policy、Referrer-Policy、X-Content-Type-Options、X-Frame-Options，OIDC「變 3 項」少了原本已有的 X-Content-Type-Options。另四類 Cache-Control、Content-Language、RateLimit-Limit、Content-Type 分布不變。「相同」僅指這八類統計，未比對 HSTS、動態 X-Request-ID、每一筆 body 或時序。
- OIDC 的[跨程序競爭](../modules/oidcserver/integration_test.go)每庫各含授權碼與 refresh token，原先以資料庫命名造成兩種子程序結果互相覆寫。分成三庫乘兩種 grant 共六份後，control、enabled、around、stack、graph 各組均為 174 筆 200、90 筆 400。每組 469 份可見回應中，stack 保留 77 份既有嚴格 CSP，另增加 392 份預設 CSP。協定測試通過不能推及瀏覽器互動頁面，故保留該入口自己的政策。
- 業務模組的 4 個既有管理端，加上 platform/features/http、platform/settings/http、security/policy/http 共 7 處已使用 AdminSecurityHeadersConfig。這 7 處可見回應均保有 no-store。platform/features 表內按一般功能中介、管理端兩組列數。破折號代表沒有這組直接 HTTP 觀察值。

### 五個模組的安全標頭與相容決策

**預設保留原回應。** 新 Application 不自動掛 SecurityHeaders。單獨使用 Options、Use 或 BuildAround 不附加安全政策。下表比較 control 與額外掛上共用鏈的 stack，各格表示有該標頭的 ResponseRecorder 筆數「原先 → 啟用」。統計取自處理結束時的 Header()，不代表每個網路封包實際送出的內容。

| 模組 | 樣本 | CSP | Referrer-Policy | X-Content-Type-Options | X-Frame-Options |
|---|---:|---:|---:|---:|---:|
| objecttags | 32 | 0 → 32 | 0 → 32 | 0 → 32 | 0 → 32 |
| objectversioning | 48 | 0 → 48 | 0 → 48 | 0 → 48 | 0 → 48 |
| serialnumber | 53 | 0 → 53 | 0 → 53 | 0 → 53 | 0 → 53 |
| realtime／SignalR | 21 | 0 → 21 | 0 → 21 | 1 → 21 | 0 → 21 |
| oidcserver | 469 | 77 → 469 | 408 → 469 | 469 → 469 | 0 → 469 |

[預設安全標頭](../transport/http/security_headers.go) 新增的值如下。這四項配置留空會套用預設值，不能靠空字串逐項停用。

| 標頭 | 新增的值 |
|---|---|
| Content-Security-Policy（CSP） | `default-src 'self'; base-uri 'self'; frame-ancestors 'none'; object-src 'none'` |
| Referrer-Policy | `strict-origin-when-cross-origin` |
| X-Content-Type-Options | `nosniff` |
| X-Frame-Options | `DENY` |

**供宿主採用的相容性建議**

以下建議由宿主在組裝時明確選擇。若宿主呼叫全域 Use，OIDC、SignalR 及既有管理端也會照順序經過它。框架不維護路徑例外清單。需要隔離時，把政策掛在目標群組或單一終端。

1. **objecttags、objectversioning、serialnumber** 沿用原掛載。宿主若明確採用這四項政策，只套在指定 API 群組或單一路由，涵蓋該鏈內的成功與錯誤回應。保留 JSON、Problem Details、無內容回應及其狀態碼。既有完整 mux 同時承載不同政策時，在原掛載點包指定終端，保留原路由匹配。無法分開掛載時，維持原 mux 政策。
2. **oidcserver** 將整個協定與管理入口留在新增的通用標頭鏈之外。保留[互動回應](../modules/oidcserver/interaction.go)的 `default-src 'none'; frame-ancestors 'none'; base-uri 'none'`（77 筆）及[協定入口](../modules/oidcserver/server.go)的 `no-referrer`（408 筆）。共用鏈的 392 筆 CSP 與 61 筆 Referrer-Policy 是額外填入。原 469 筆 nosniff 及 298 筆 no-cache, no-store、171 筆 no-store 分布不變。不可將新 DENY 或 CSP 視為既有瀏覽器嵌入與互動流程的相容保證。
3. **realtime** 讓 [SignalR](../modules/realtime/signalr/endpoint.go) 的 OPTIONS、negotiate 與 WebSocket 升級共用原入口，保留 Origin、CORS、協商與升級行為。原有 1 筆 nosniff 變成 21 筆，淨增 20 筆。77 次呼叫中只有 21 次可直接讀取標頭，不能外推到其餘 56 次或所有 101 握手。
4. **共用宿主** 既有 Admin 包裝不重複掛載。已存在的站台或代理安全政策保持原狀。全域 Use 會涵蓋所有內層路由，Group 不會取消已套上的外層政策。不得先全域加標頭再由例外路由刪除，否則也可能刪掉原有政策。
5. **HTTPS 與回退** 預設組態在 TLS 或可信 ClientInfo 判定 HTTPS 時還會設定 `Strict-Transport-Security: max-age=63072000; includeSubDomains`。此條件見[既有 HTTP 測試](../transport/http/http_hardening_test.go)，不在本次八類計數內。HSTS 由站台或代理統一負責，僅採用上述四項的路由須明確將該組態的 HSTS 欄位設為空，保留原有站台標頭。回退時只移除新增的包裝。瀏覽器已接收的 HSTS 會依 [HSTS 到期規則](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Strict-Transport-Security#expiration) 繼續生效，移除中介不會立即撤銷。

**相容驗收**　預設組裝維持原值及原本缺少的欄位。選配組裝僅允許指定入口出現明示差異，保留原拒絕、重新導向、快取與協定行為。若與宿主原契約衝突，該入口保留原 Handler，其他群組可獨立採用。現有證據涵蓋上述統計與原案例斷言，未宣稱逐筆瀏覽器渲染或線上代理結果。

### 十五個業務模組

| 模組 | 套件 | 頂層／含子測 | 呼叫／可讀取狀態 | 共用鏈標頭 | 保留的契約與相容處理 |
|---|---:|---:|---:|---|---|
| accountimport | 1 | 3／17 | — | — | 保留 New(Config) 與匯入授權，批次工作不繼承 HTTP scope。 |
| apikey | 2 | 35／66 | — | — | NewService(Config) 仍由驗證端使用。宿主若掛 API Key 路由，沿用 Credentials，不能強制 Bearer。 |
| deviceauth | 2 | 14／17 | — | — | NewService(Config) 保留原裝置流程，不能把待驗證狀態當成可信身分。 |
| identity | 5 | 81／188 | 134／134 | 相同 | NewService、上游 oidc.Config 和 http.Options 各自保留。管理端保有 no-store，登入回呼依原規則。 |
| objecttags | 4 | 6／6 | 32／32 | 變 4 項 | NewService(store, opts...) 保留可見性與分享橋接。安全標頭由宿主選配。 |
| objectversioning | 4 | 8／14 | 48／48 | 變 4 項 | 保留 Store、Option、版本及資源檢查。禁止外層快取或重試寫入。 |
| oidcserver | 2 | 20／56 | 1351／469 | 變 3 項 | 保留 Module.Tenants、認證 Provider、協定回應與自主 UOW。禁止套全域 CSP 至互動頁。 |
| organization | 2 | 23／50 | 33／33 | 相同 | 分開 StoreOptions 與 http.Options，保留組織 Scope 授權與管理端標頭。 |
| processmanager | 2 | 7／7 | — | — | NewRunner 與 RunnerOption 保留。每次處理重建操作情境。 |
| pubkeyauth | 2 | 12／15 | — | — | NewService(Config) 掌管原始憑證標頭。中介不得先消耗或改寫驗證輸入。 |
| realtime | 3 | 58／152 | 77／21 | 變 4 項 | 保留 Hub、Gateway、signalr.Options 與獨立 drain。連線不持有 Operation。 |
| serialnumber | 2 | 14／28 | 53／53 | 變 4 項 | SettingsStore、Counter、ValueSourceRegistry 與 Option 照舊。租戶編號規則不凍結。 |
| sharelink | 3 | 4／4 | 26／26 | 相同 | 保留 NewService 與匿名兌換，管理政策不外推至公開路徑。 |
| webhook | 3 | 10／23 | 29／29 | 相同 | 分開 DeliveryPolicy、ServiceOption 和 HTTP 管理端。入站中介不套用到出站投遞。 |
| workflow | 2 | 12／12 | — | — | NewEngine 與 EngineOption 沿用，流程狀態不轉成啟動快照。 |

### 共用能力

| 共用能力 | 套件 | 頂層／含子測 | 呼叫／可讀取狀態 | 共用鏈標頭 | 保留的契約與相容處理 |
|---|---:|---:|---:|---|---|
| application | 1 | 13／29 | — | — | Command／Query 仍由應用層建立交易邊界。 |
| domain | 1 | 8／21 | — | — | 實體、值物件與領域事件不依賴 HTTP 或 Options。 |
| events | 7 | 38／67 | — | — | database、distributed、inbox、local、nats、outbox、postgres 維持既有投遞與消費情境。 |
| kernel/ambient | 1 | 5／5 | — | — | 依組裝隔離私有 slot，禁止傳遞舊請求的操作物件。 |
| kernel/app | 1 | 10／10 | — | — | 沿用 Roots、Sources、StartupChecks、Participants 與 OnReady。 |
| kernel/clock | 1 | 6／6 | — | — | 沿用內建 Clock／TimerClock 及替換規則。 |
| kernel/config | 1 | 10／21 | — | — | Loader 唯一合併來源，Reader 僅提供 Lookup。 |
| kernel/di | 1 | 16／29 | — | — | 保持 token、生命週期、Seal 與有界 Close。 |
| kernel/module | 1 | 90／210 | — | — | 保留直接依賴、Export、私有別名、Replace 與註冊窗口。 |
| kernel/runtime | 1 | 34／53 | — | — | 只在 StartRoot 加入選配物化步驟，舊 Start 不變。 |
| kernel/vfs | 1 | 11／30 | — | — | 只計入既有回歸，無功能變更。 |
| observability | 1 | 8／13 | 338／13 | 變 4 項 | Telemetry.HTTP 另設 X-Request-ID。保留 Health 與 Ready 探針語意。 |
| persistence | 13 | 151／325 | — | — | 含 uow、database、datafilter、idempotency、migration、seed、tenantdb、三庫與 bob／ent。保留方言選擇和交易所有權。 |
| platform/audit | 2 | 22／24 | 35／35 | 變 4 項 | 保留稽核鏈、匯出和驗證授權，不重複寫入稽核。 |
| platform/blob | 4 | 29／44 | — | — | 含 S3。用戶端與串流資源留在服務中。 |
| platform/cache | 2 | 19／30 | — | — | 含 Redis。連線、租戶鍵與失效邏輯不移至 Options。 |
| platform/definitions | 2 | 3／6 | — | — | 保留定義註冊與既有驗證。 |
| platform/features | 3 | 11／21 | 4／4、52／52 | 變 4 項、相同 | RequireFeatureMiddleware 依賴已建立的情境，管理端沿用 Admin 標頭。 |
| platform/i18n | 2 | 7／11 | 3／3 | 變 4 項 | 外層可協商語言。租戶時區依可信 binding 解析。 |
| platform/jobs | 3 | 24／66 | — | — | Job 執行時重新授權及開 scope，不能捕獲 HTTP scope。 |
| platform/lock | 2 | 8／9 | — | — | 保持既有鎖生命週期，不由全域中介取得。 |
| platform/ratelimit | 1 | 9／12 | 7／7 | 變 4 項 | 沿用 ClientInfo、429、503 與限流標頭。租戶維度須有可信情境。 |
| platform/sequence | 1 | 4／4 | — | — | 沿用計數服務，不以 Options 保存目前序號。 |
| platform/settings | 3 | 29／45 | 35／35 | 相同 | 動態值、加密、租戶層級與失效由原服務處理。 |
| platform/statemachine | 2 | 7／13 | — | — | 保留狀態轉移與守衛，設定驗證不能取代動作授權。 |
| security/authn | 1 | 25／42 | — | — | 保留認證與錯誤契約，各入口選擇憑證。 |
| security/identity | 1 | 17／17 | — | — | 由可信驗證安裝 Principal。 |
| security/keyring | 2 | 21／26 | — | — | 只傳識別資訊，密鑰及 Manager 留在服務邊界。 |
| security/policy | 3 | 33／81 | 60／60 | 相同 | 保留入口與資源授權，管理端沿用 Admin 標頭。 |
| security/scope | 1 | 9／20 | — | — | 維持 ScopeRef 與 binding，DI scope 不授權。 |
| tenancy | 3 | 14／19 | — | — | 含 database、postgres。租戶提示不得提升成可信 Tenant。 |
| transport | 2 | 42／122 | 19／19 | 變 4 項 | 直接包裝計數僅 propagation。http 主套件另有 Pipeline、Endpoints、版本路由和 admission 回歸。 |

### 重現與追溯

在 [原型說明](../_probe/README.md) 的 prepare.py 與短效憑證準備之後，使用該文件相同的專用 project 名稱與空專案檢查。下列為本次矩陣所用命令，放在該文件整合流程的 try 區塊中取代原有啟動與執行步驟。finally 對同一專案與兩份 compose 檔執行 down --volumes 並清除測試憑證。這次專用容器、網路及短效憑證已清除。

~~~powershell
$env:GOTOOLCHAIN='go1.27.4'
docker compose -p $project -f _probe/integration.yaml -f _probe/extra.yaml up --pull never -d --wait --wait-timeout 130
if ($LASTEXITCODE) { throw 'Fixture startup failed' }
docker compose -p $project -f _probe/integration.yaml -f _probe/extra.yaml ps --format json | Set-Content _probe/gen/services.jsonl
go run ./_probe/driver
if ($LASTEXITCODE) { throw 'Overlay generation failed' }
python _probe/graph.py
if ($LASTEXITCODE) { throw 'Graph generation failed' }
python _probe/matrix.py plain
if ($LASTEXITCODE) { throw 'Baseline failed' }
python _probe/matrix.py enabled
if ($LASTEXITCODE) { throw 'Enabled comparison failed' }
foreach ($mode in 'control','around','stack','graph') {
    python _probe/matrix.py $mode root op
    if ($LASTEXITCODE) { throw "Comparison failed for $mode" }
}
~~~

本機記錄位於 _probe/gen。以各組的 jsonl 依 Package、Test、Action 及筆數比對，另核對同組 stats 中的 all、inner、outer、status 和 header。OIDC 主檔已合併六份子檔，不能再加一次。限定配置見 [整合環境](../_probe/integration.yaml) 與 [額外服務](../_probe/extra.yaml)。原型的 [HTTP 順序](../_probe/http_test.go)、[Scope](../_probe/scope_test.go)、[設定](../_probe/options_test.go)、[反例](../_probe/limits_test.go) 與 [Linux race 紀錄說明](../_probe/README.md) 屬獨立證據，未將全矩陣宣稱為 race 執行。

## 四、交付次序與驗收

以下是正式開發時的交付準則。本文不更動正式規範、版本或既有驗收狀態。

| 次序 | 交付內容 | 驗收條件 |
|---|---|---|
| 1　契約 | 依[實作規範](panGOlin-framework_實作規範書.md) §2、§3、§5、§13、§16 與[里程碑](panGOlin-framework_里程碑規劃書.md) 同步加法行為、故障案例及唯一交付映射。 | WP03／M1 對應 MOD-001～003、CFG-001、OPS-001 及 A01、A02、A15、A46、A47。WP07／M2 的 HTTP 邊界對照 API-001／002、A14、A48。保留既有 ID、歷史證據及版本快照。 |
| 2　HTTP 與 Options 可獨立交付 | 新增選配組裝與 Root 的設定階段。保持公開 RootBuilder、Runtime、Host.Start、runtime.Options、Config Reader 和現有 constructor 相容。 | 不啟用任一能力時原入口不變。只開 HTTP 時保留原 Handler、群組順序、方法、404／405、短路及提交語意。只開 Options 時固定優先序、凍結、隔離兩個 Host，錯誤不得進入工廠。保留核心規則的既有錯誤行為。Options 回呼的啟動失敗與 panic 採安全診斷。 |
| 3　官方中介靜態分析 | 提供獨立警告輸出與官方順序文件，覆蓋 IP 限流、內部傳播與功能檢查兩類確定衝突。 | 不確定時不報，不因順序警告失敗，不自動修改或重排，不加入執行期。 |
| 4　整合 | 移植型別綁定、驗證後政策、協定隔離、啟停與併發案例。 | 缺依賴在 Seal 失敗，無越權解析、重複關閉或操作洩漏。涵蓋 32 個併發請求的共用與隔離、短路、取消、panic、工廠與清理失敗、Ready 前拒收、Drain 超時及啟動回收。授權與三庫交易維持原順序，提交未知不得成功。 |
| 5　相容與文件 | 依[品質規範](panGOlin-framework_工程品質與防回歸驗證規範.md)及[開發指南](../docs/guides/development.md) 對齊 API 清單、套件 README、索引、可執行範例、升級說明。 | 正式版本同一 commit 的契約、替換邊界、兩種 Profile、既有模組與子模組、三庫、遙測、SignalR、OIDC、race 與覆蓋率依專案既有 Gate 判定。只接受明示選配差異。 |

**回退方式**　宿主移除選配包裝並恢復原終端，保留原 ServerParticipant。Options 可獨立撤回 Add 與消費端轉接，恢復原 Config 與來源映射後重建 Host。兩者都無資料回填或 schema 遷移。
