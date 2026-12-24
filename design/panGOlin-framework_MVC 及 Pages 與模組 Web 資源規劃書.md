# panGOlin-framework｜MVC、Pages 與模組 Web 資源規劃書

**這套設計可採用。** 靜態檔、模板、MVC、Pages 分別啟用。宿主明示路由和安全政策，框架提供機制，外部 UI 套件或宿主提供畫面與 Go 行為。未啟用時不收集資源、不開目錄、不掛路由、不替換 API 的 Handler 或 middleware。

本計畫對應 [VERSION](../VERSION) 的 `0.9.0-dev`、`f0f1dba277991822bed9336792762b0c4f4630ad`。以[實作規範](./panGOlin-framework_實作規範書.md) §1–3、§4.3、§5、§7、§13–14、§16 和 [ADR21](../docs/adr/ADR21-v082-framework-gap-remediation.md) 為準。下文的新增名稱是實作目標，尚未公開或排入發行版本。

## 一、選型與證據

| 選擇 | 實測根據與邊界 |
|---|---|
| 一份來源清單產生兩個 Overlay | `TestOrder`、`TestViews` 驗證四層覆寫、移除回復和模板同名衝突。`TestSplitWire` 用 32 個本機 HTTP 請求驗證分離後的公開、私有資源。多一次組裝換得明確的公開範圍。 |
| 預設嵌入，開發期按授權根開檔 | `TestLink` 在 Windows 重現父根加 `fs.Sub` 讀到私有檔。直接於 wwwroot 開 `os.Root` 才擋下該連結。 |
| 保留動態分支，靜態缺檔才交給下一層 | `TestStatic`、`TestRoutes` 驗證路徑、條件請求、SPA 退回首頁及路由遮蔽。`TestSeekableAssets` 驗證可 Seek 的檔案與兩種已選定的內容版本。 |
| Root 單次收集與共用 Endpoint 流程 | `TestSinglePass` 驗證插入收集的時機。`TestSharedEndpointWriter`、`TestSessionBoundary` 驗證成功回應分支及宿主憑證介面。`TestHTML` 另驗證 Operation 生命週期與 UOW 次序。 |
| 獨立組裝與相容性 | `TestOnlyPage`、`TestBoot`、`TestExistingJSON`、`TestDrain` 分別驗證僅帶 Pages 的模組、啟動檢查與 DI 可見性、既有 JSON 回應，以及停機排空。 |

在 Windows amd64、Go 1.27.4 的隔離工作樹中，15 項原型驗證均通過，包含 12 項一般測試和 3 項透過 `go test -overlay` 模擬新增接點的測試。後者沒有改變正式 API。單次收集、Operation Handler、正式 Endpoint 成功回應各有證據，仍須在交付時以同一條正式請求驗收。原型使用測試身分及交易資源，沒有證明實際資料庫提交結果、正式工作階段或跨平台行為。

## 二、責任與公開 API 形狀

### 依賴方向

| 位置 | 責任 |
|---|---|
| `kernel/vfs` | 沿用 [BuildOrdered、MountSpec、MountLayer、Overlay](../kernel/vfs/vfs.go)。維持純 `io/fs`，不引入 HTTP、DI 或模組發現。 |
| `kernel/runtime`、`kernel/app` | 只提供可選的 Root 走訪與宿主組裝入口。核心不認識任何 Web 類型、業務模組或 UI 套件。 |
| `transport/http/webassets` | 將已驗證的 owner、資源 ID、宣告及覆寫層轉為分離的公開與模板 FS。負責名稱、重疊、來源診斷。 |
| `transport/http/staticfiles` | 只依賴標準庫與宿主給定的公開 FS。獨立使用不需要模組、DI、UOW、SPA 或路由器。 |
| `transport/http/views` | 以 `html/template` 編譯及渲染。只收邏輯名稱、模板 FS 和 ViewModel，可單獨使用。 |
| `transport/http` | 以既有 `Endpoints` 為基礎建立 HTML Endpoint，負責 admission、UOW、狀態碼、錯誤及寫出。透過型別化渲染函式隔離模板實作。 |
| `transport/http/mvc`、`transport/http/pages` | 分別組織 Controller 動作、Page 多方法綁定。單向呼叫父套件的 Endpoint 工廠，父套件不反向匯入。兩者都回傳一般 `http.Handler`，不各自建立 middleware、交易或伺服器。 |
| 宿主及外部 UI 套件 | 持有嵌入檔、主題、ViewModel、Go Handler、路由與業務政策。透過公開 Application／Query Port 呼叫業務。Domain、Application 不匯入 Web 套件，框架也不匯入 examples、產品 UI 或具體 DB。 |

### API 慣例

以下為擬新增介面的命名與行為約束。沿用 [RootHost](../kernel/runtime/root.go)、[RunOption](../kernel/app/app.go)、[Endpoint 工廠](../transport/http/endpoints.go) 及 [SPAConfig](../transport/http/spa.go) 的分工。

- **資源與模板**採 `webassets.BuildOrdered` 和 `views.New`。建構時檢查必要參數、typed nil、選項及重複宣告，複製可變清單和 map，成功才交付唯讀結果。`webassets` 以受信任的 owner 與宣告配對，不公開可改寫的掛載表。
- **靜態檔**採 `staticfiles.New(staticfiles.Config)`，回傳 `func(http.Handler) http.Handler` 與 `error`。Config 的 FS 必填、URL 前綴空值預設 `/`。與只能作終端的 `NewSPAHandler` 分開。宿主可直接將工廠結果套在 next 上。
- **HTML**採套件層泛型函式 `HTMLQueryEndpoint[Res]`、`HTMLCommandEndpoint[Req, Res]`，回傳 `(http.Handler, error)`。沿用 `*Endpoints`、`QueryInput`、`Input[Req]`、`opts ...EndpointOption`。傳入有型別的動作與渲染函式，選配 Operation 的動作由受限工廠逐請求建立。不可將 `http.ResponseWriter`、全域 Resolver 或未驗證的模板名交給業務動作。MVC、Pages 共用同一組選項。
- **相容性**以新增函式、獨立小介面和私有實作擴充。保留 `Host`、`RootHost`、`module.Runtime`、`module.Module`、`Dependency`、`runtime.Options`、`EndpointConfig`、`PipelineOptions`、`SPAConfig` 和既有泛型簽章，不追加會破壞未鍵名建構的欄位。建構失敗回錯，包裝錯誤保留 `errors.Is/As`，不用 panic 作為呼叫端契約。
- **組態**由宿主將既有 defaults、file、environment、CLI 依優先序解析為具體設定。FS、Handler 和函式採明確注入。通用 Middleware／Options 可直接轉接建構結果，無須假設 `app.Use`、`UseStaticFiles`、`AddViews` 或 `MapPages` 存在。需要時間或計時器時沿用 `kernel/clock`，不在套件內另建時鐘。

### 目錄與局部覆寫

沿用 [Razor Class Library 同路徑覆寫](https://learn.microsoft.com/en-us/aspnet/core/razor-pages/ui-class?view=aspnetcore-10.0)的使用體驗。以下兩個目錄屬於外部 UI 套件的傳輸層。

```text
alpha/
  resources.go                      # go:embed wwwroot Views Pages
  home_controller.go
  index_page.go
  wwwroot/css/site.css
  Views/Home/Index.html
  Views/Shared/Layout.html
  Views/Shared/Part.html
  Pages/Index.html
beta/
  ...                               # 同名檔案可共存
host/overrides/
  wwwroot/modules/alpha/css/site.css
  Views/alpha/Shared/Part.html
```

| 原始檔 | 合成後邏輯名稱 | 用途 |
|---|---|---|
| alpha/wwwroot/css/site.css | wwwroot/modules/alpha/css/site.css | 預設 URL `/modules/alpha/css/site.css`，配置 `/s/` 後為 `/s/modules/alpha/css/site.css` |
| alpha/Views/Home/Index.html | Views/alpha/Home/Index.html | MVC 動作選擇的 View |
| alpha/Views/Shared/Layout.html | Views/alpha/Shared/Layout.html | 該模組的版型 |
| alpha/Pages/Index.html | Pages/alpha/Index.html | 只由宣告的 Page 入口渲染 |

只需在宿主放上述兩檔，即可更換 alpha 的樣式與 Partial，保留原 Layout、Page、Go 邏輯及 beta 全部內容。要替換單頁則加 `host/overrides/Pages/alpha/Index.html`。若宿主嵌入覆寫目錄，先用 `fs.Sub` 去掉 overrides。嵌入路徑僅列存在的目錄，純 Pages 可只攜帶 Pages。

## 三、模組收集、覆寫與生命週期

### 資源契約

1. 外部 UI 模組可選擇提供 `Resources() (string, fs.FS, error)`。沿用原型宣告的資源 ID 和來源 FS，owner 一律由宿主取得。模組名稱可能含 Go 路徑，另用穩定 ID，限定 `^[a-z][a-z0-9-]*$`。禁止自行指定其他模組的掛載位置。未提供宣告時完全略過。
2. 依穩定拓撲順序讀取可信嵌入來源的 `wwwroot`、`Views`、`Pages`。只略過確實不存在的可選目錄。公開 FS 內的實際鍵是 `modules/{id}/...`，私有 FS 內是 `Views/{id}/...` 及 `Pages/{id}/...`。上表的 `wwwroot/` 是邏輯根，URL 不帶該段。獨立站台檔可在宿主公開根，`modules/` 留給已知模組。
3. 優先序固定為模組預設 → 單一可選主題 → 宿主 → 明示開發目錄。後三層沿用上述邏輯路徑，先分根再掛載。同一路徑取最高優先的完整檔案，目錄合併，`ReadAll` 只供診斷。檔案不存在才回下一層。權限、讀取或解析錯誤不可退回舊檔掩蓋失敗。移除嵌入覆寫要重新建置，移除實體覆寫在下一次查找生效。不提供刪除底層檔案的特殊標記。
4. 在建立 Overlay 前檢查空值、重複 ID、未知 owner、未知模組覆寫、同層重複、非目錄、檔案與目錄同名或祖先衝突，以及大小寫不敏感平台上的別名。對掛載來源分層檢查，避免只列舉合併結果而漏掉被遮蔽的衝突。`BuildOrdered` 只使用給定順序，這些額外檢查屬於 webassets。錯誤附 owner、層、邏輯路徑和 cause，實體路徑不回傳用戶端。
5. 正式環境預設 `embed.FS`。開發期由宿主為每個實際授權根分別 `os.OpenRoot`，將 `Root.FS()` 掛在對應位置。`wwwroot` 不得包含私有模板、上傳、憑證或任意可寫內容。禁止把共同父目錄經 `os.DirFS` 或 `fs.Sub` 後視為隔離。受信任的設定根本身也須確認歸屬與互不重疊。封存只固定掛載表，不保證底層可變檔案的一致性。開發期不快取可變檔案的內容與 ETag。

### 三種宿主入口

| 使用方式 | 接入方式 |
|---|---|
| 明示清單 `Host.Start` 或獨立 `net/http` | 沿用 `Registry.Plan()` 回傳的 `Plan.Ordered`或宿主明示順序，另傳對應資源清單與 Handler。既有 `module.Module` 無資源欄位。維持既有 Resolver 語意，無隱式 Root 發現。 |
| 直接以 `runtime.New` 組裝 Root | 擬提供 `runtime.StartRootWithVisitor(ctx, host, visit, roots...)`。仿照 `runtime.StartRoot` 查詢獨立小介面。未支援、無效 host 或 visit 回錯，不強制轉成私有 `*host`，不默默漏掉模組。原入口維持原行為。 |
| `app.Run` | 擬新增 `app.WithRootVisitor` 作為 `RunOption`，由 [app.Run](../kernel/app/app.go) 在有設定時轉交同一啟動入口。保留 `Roots`、`Sources`、`StartupChecks`、`Participants`、`WithClock`、`OnReady`。只使用明示資源時無須此選項。 |

`Visitor` 為宿主組裝函式，以 context、受信任的模組名稱及當次實例為輸入並回錯。不把可變的 RootPlan、其他模組的實例清單、容器或 Builder 傳給模組。只取宣告和來源，不保存實例供請求解析，不在回呼內重入 Host。只允許一次自動收集，逐筆檢查取消。`ProbeStart` 的具體型別斷言與原型手建的 RootPlan 僅為測試手段。新公開函式與 app 選項尚未實作。雙讀原型只說明舊 API 的組合能力，正式路徑不重跑 `LoadRoot`。

### 啟動、失敗與停止

1. [Root 啟動](../kernel/runtime/root.go)先驗證 Type 閉包、版本與 DAG。依序完成所有模組的 PreConfigure、Configure、PostConfigure，再驗證 Config 並 Seal DI。保留受信任 owner 與註冊窗口。Builder 不解析服務，Seal 後不再 Add、Export 或 Replace。
2. 僅在啟用自動收集時，於 Seal 後、StartupChecks 前依 `plan.Plan.Ordered` 逐筆讀取同一份 `plan.Instances`。此為新增步驟。使用宿主私有、每次啟動獨立的收集器，不共享全域狀態。保留所有既有 StartupChecks 和 RequiredScopeKinds 檢查。資源檢查只使用宣告，禁止將 [StartupChecks 的全域服務視圖](../kernel/runtime/host.go) 留給請求使用。
3. 啟動檢查建立兩份 Overlay、編譯必要模板、驗證路由描述與衝突。實際 Endpoint、授權依賴及 Operation 工廠在有權限的模組 Start 以其受限 `Runtime` 完成綁定。宿主先建立私有 mux，檢查註冊全部成功後才發佈。任何錯誤都不得 Ready。試註冊不能取代實際 mux 的檢查。
4. 已建好的 HTTP 入口只在宿主允許接入後提供服務。`app.Run` 可用 `OnReady` 開啟接入，啟動錯誤要在可回錯的 Start 內處理。[生成宿主](../internal/scaffold/assets/common/internal/app/app.go.tmpl)在 Start 內建立 listener 並啟動 Serve，早於 Host 完成 Ready。啟用新組裝時須封住這段窗口，未 Ready 不進業務或公開檔案分支，保留現有健康檢查與 Serve 錯誤通道。
5. `ServerParticipant` 透過 `runtime.New`、`app.Participants` 或 [Start 期間註冊](../kernel/runtime/participant.go)擇一交付。既有 bridge 直接沿用，不重複登記其 WorkGroup。`Attach` 綁定同一伺服器，`Wrap` 包覆所有分支。停止時撤銷 Ready → Quiesce → Drain → 逾時或錯誤則 Cancel 並有界再 Drain → 反序 Stop → Container 清理。已到達 Wrap 的新請求回 503、`SERVICE_DRAINING` 和 `Retry-After: 1`。
6. 只宣告資源的回呼不開實體目錄。若宿主在啟動檢查開啟 `os.Root`，由外層組裝者持有並在啟動失敗或 Host 停止後反序 Close，不能依賴未進入 Start 的模組 Stop。獨立使用則由建立 FS 的呼叫端關閉。已有 DI Cleanup 的資源只由 DI 關閉。請求自行關閉每個檔案和 Operation。保留主要及清理錯誤，不重複 Close。

## 四、HTTP 分流與公開檔案

### 同一網站的分流

```text
ClientMiddleware（使用受信任代理時）
  SecurityHeaders(default)
    ServerParticipant.Wrap
      宿主按路徑歸屬分流
        API、健康、協定、即時通訊 → 既有 Handler
        /mvc、/pages → 頁面 mux → 敏感頁標頭 → HTML Endpoint
        /app/ → StripPrefix("/app") → NewSPAHandler
        其餘 → 靜態 middleware → NotFound
```

- 先依完整路徑或區段邊界保留動態範圍，涵蓋裸前綴和其子路徑。方法判斷交由所屬路由器，避免只有 `GET /pages/{id}` 時 POST 落到 `/`。`ServeMux` 的 GET 亦匹配 HEAD。保留 API 既有 401、403、404、405、版本、棄用標頭與 OpenAPI。不得根據已寫出的 404 再嘗試其他 Handler。
- 宿主以實際配置保留 `/api`、`/livez`、`/readyz`、`/books`、`/.well-known/`、OIDC、SignalR 等已啟用範圍。生成宿主還有 `realtime.mount` 和 `foundation.OptionalHandler`。若已有 `/`，預設採明示的資產前綴，或由宿主合成唯一根。任意 Handler 的內部規則不可推知，未宣告歸屬時拒絕兩個根搶同一路徑。
- 新增路由由宿主維護 owner、HTTP 方法、pattern 與來源。跨分支先檢查保留範圍，再用實際 mux 檢查重複、同義、歧義、非法樣式及空 Handler。僅在註冊邊界將 `ServeMux.Handle` 的衝突 panic 轉成可追查的啟動錯誤。沿用 [VersionGroup.Handle](../transport/http/versioning.go) 的回錯方式，不能以 `HandleUnversioned` 的無回傳值判斷成功。一般 HTML 路由不自動納入 API 文件。
- [SPAHandler](../transport/http/spa.go) 使用自己的公開 FS，保留 index 必填檢查、History fallback、APIPrefixes、ImmutablePrefixes 與原有快取。套用 StripPrefix 後，以 SPA 實際收到的路徑配置排除清單。SPA 在網站根時，明確資產前綴的缺檔應終止為 404，其餘導覽才送 SPA。它會自行回應 404、405 或首頁，不能直接充當靜態 middleware。

### 靜態檔行為

| 條件 | 結果 |
|---|---|
| 未匹配前綴或非 GET／HEAD | 原樣呼叫 next 一次，未先讀檔、寫標頭或改寫路徑。`/s/` 不匹配 `/s2/`。 |
| 前綴本身、目錄或確定缺檔 | 交給 next 一次，不列目錄、不自動找 index、不自行重新導向。首頁由宿主指定。 |
| 非法路徑、越界、權限拒絕、特殊檔案 | 終止並安全回 404，不退回低層檔案或 SPA。其他 I/O 錯誤及超限回安全 500，已開始傳送則只終止並記錄。 |
| 一般檔案 | GET 回內容，HEAD 使用同一份中繼資料且無 body。處理條件請求 304／412、Range 206／416，命中不再呼叫 next。 |

**路徑。** 建構時驗證前綴是絕對 URL 路徑、無 query、fragment、點段或空白歧義。先做方法與前綴判定，再在原始請求尚未被 `ServeMux` 清理或重新導向前檢查靜態候選。對照 `EscapedPath` 與已解碼的 `URL.Path`，不重複解碼。拒絕編碼分隔符、點段、反斜線、NUL、空段、隱藏檔、裝置名稱與平台別名，最後檢查 `fs.ValidPath`。靜態檔專用的嚴格檢查僅套用於靜態檔候選路徑。API 路由參數與合法協定路徑不受靜態檔規則影響。

**快取。** 以副檔名決定 MIME，未知類型用 `application/octet-stream`，命中加 `nosniff`。預設 `no-cache`，已有 `no-store` 不得放寬。僅由宿主保證內容定址的不可變檔可長期 immutable，開發覆寫禁用。按實際 bytes 計算強 ETag 後交 `http.ServeContent`。Go 1.27.4 的 `net/http/fs.go` 中 `serveError` 預設會移除 Cache-Control 等標頭，驗收須檢查最終 416 回應，必要時由回應寫出層保留較嚴格的 `no-store`，不依賴全程序環境開關。

**大小及內容版本。** 可變檔與不可 Seek 的來源以設定上限有界讀取，同一份 bytes 用於 ETag 和回應。不可變且可 Seek 的大檔開獨立檔案，依實測方式串流計算雜湊、回捲後送出。只有不可變來源才可預算並重用雜湊。原型 1 MiB 是測試限制。預設傳原始版本，宿主協商預壓縮內容時，分開 ETag、設定 Content-Encoding 並合併 `Vary: Accept-Encoding`。框架不自動協商或壓縮。

## 五、MVC、Pages、授權與回應

### 使用方式

| 示意路由 | 明示的 Go 動作 | 模板 |
|---|---|---|
| `GET /mvc` | HomeController.Index，Query，讀取權限 | `Views/alpha/Home/Index.html` |
| `GET /pages/index` | IndexPage.OnGet，Query，讀取權限 | `Pages/alpha/Index.html` |
| `POST /pages/index` | IndexPage.OnPost，Command，寫入權限與資源政策 | 同一 Page，確認交易完成後才渲染 |

宿主註冊方法值或型別化工廠、動作政策、模板 ID、Layout 和 Partial 清單。Page 不需要 Controller，單一 View 或 Page 可以不要 Layout。模板覆寫不能新增路由、替換動作或變更權限。首版不掃描檔名開路由，不反射尋找方法，不執行 Razor 或動態 Go。POST 沿用嚴格 JSON 輸入，傳統瀏覽器表單繫結不在本次範圍。

### 模板集合

以資源 ID 及入口完整邏輯路徑隔離集合，先決定每個檔案的最高有效層，再明示命名。避免跨模組 `ParseFS` 只依 basename 選檔。Layout 範例為 `[{{template "body" .}}]`，內容以 `{{template "part" .}}` 引用 Partial，無 Layout 則直接執行內容。拒絕重複別名、未宣告引用和額外 define。路徑來自宣告，URL、query 與 DTO 不可指定任意模板或檔案。

正式環境啟動時以無副作用的安全樣本試渲染，檢查缺檔、語法、引用與轉義。發布後不可重新 Parse 或 Clone 已執行的集合。只共用編譯結果，每次用自己的有界緩衝。開發時按入口重建完整集合，失敗回安全錯誤，不改寫正在使用的集合。多檔同時編輯不提供原子快照。依 [Go 模板安全模型](https://pkg.go.dev/html/template) 信任模板作者，限制可用函式，傳入純資料，避免原始 HTML、request、服務、延遲查詢與交易物件。

### DI 可見性與替換

一般模組用 `b.Services().Add` 或 `module.AddOperation` 註冊私有服務。**只有跨模組解析或替換才需要匯出契約。** 依 [Root DI 指南](../docs/guides/root-module-di.md)，消費方直接相依契約擁有者。`modules.UserRoot` 的傳遞相依不會自動授權生成宿主取得每個 UI 模組的私有 Handler。宿主需要公開契約時明示 Type 邊，或由擁有者自行建立受限動作。既有 `foundation.Module` 仍擁有 UOW、Scope 等平台契約，業務模組不反向依賴 app root。

下例為兩個模組各自的 Configure 片段。使用同一份匯出的 Action 介面型別。對應 `TestBoot`、`TestHTML`。

```go
// 契約擁有者
return module.AddAndExportOperation[Action](b.Services(), NewDefaultAction)

// 直接相依契約擁有者的宿主
return b.Services().ReplaceContract(
    module.Contract[Action](), NewCustomAction, "宿主自訂處理流程", module.Operation(),
)
```

替換需有既存實作及非空理由，保留原契約身分與 owner。首次提供用 Add／As，僅在真實歧義時 Bind。Singleton 只保存不可變設定、路由、模板與安全工廠，不能捕獲 Operation、請求或舊 UOW。使用 Start 所得受限 `Runtime.OpenScope` 或 `module.OpenScope(ctx, rt.Services())`，每個請求只開一個所需的 DI Scope。不同 owner 不共用 Resolver。

### 受保護 HTML 請求的共同流程

1. **入口組裝**沿用 [NewEndpoints](../transport/http/endpoints.go)。正值 Timeout、MaxBodyBytes、Manager、Tenant 與 Scope Resolver 必填。Authenticate 與 AuthenticateCredential 擇一。至少設定 `WithEntry` 或 `WithPermission`，後者要求 Authorize，兩者並用時皆須通過。保留單租戶 `WithSingleTenant` 的邊界。公開純模板由宿主明示，不能藉此進入受保護的業務 UOW。
2. **驗證與範圍**沿用外層 Trace、請求 ID、Timeout、Recover、Credential、Authenticate、Tenant、Scope、Permission／Entry。多來源用 `OneCredential`，拒絕重複、衝突、Challenge、Pending。路由與標頭只提供候選值，依 [scope.Select](../security/scope/selector.go) 的衝突與明示要求選擇，再由 Resolver 授權綁定。DTO 有 owner 時解碼後用 `scope.MatchOwner` 核對。不得從 body 建立 binding。
3. **輸入**沿用 `readBoundedBody`、`WithTimeout`、`WithMaxBodyBytes`。Query 拒絕非空 body、`WithIdempotencyHeader` 和 `WithResourcePolicy[Req]`，可用 `WithResourceCheck`。Command 先檢查冪等標頭，再嚴格解碼，拒絕 null、重複鍵、未知欄位和尾隨內容。格式錯誤 400、超限 413、Validate 失敗 422。未通過不開業務 UOW。
4. **Scope 與交易**拒絕已存在的頂層 UOW。若使用 Operation 動作，在 admission 與驗證後建立請求 Scope，立即安排有界 Close。共用 Endpoint 的 `application.Query` 或 `application.Command` 流程，明示 ReadOnly 或 Transactional ReadWrite。頂層 UOW 重新 admission。於 callback 中依序執行適用的 ResourcePolicy、ResourceCheck，再解析與呼叫動作。所有業務調用使用 callback 的 context，不能以 `Input.Request.Context()` 取代。動作不得寫 HTTP、另開獨立根交易或自行提交。只有最外層確認完成後才可回應。
5. **應用授權**保留 Use Case 的安全檢查。依 [Runner](../application/runner.go) 與 ADR21，預設 `AuthzTimingInUOW`，明示時才採其他時機。入口 Permission 不能取代業務授權。使用 Runner 時遵守相同 manager、Required 加入與選項相容規則。其 BeforeUOW 是相對於 Runner 自身的呼叫，無法取代 Transport 在外層交易之前的 Entry。
6. **完成與關閉**成功回應或安全錯誤寫出後，釋放 Operation，再讓 WorkGroup 完成。取消、panic、讀寫失敗亦須清理。保留清理錯誤及操作 ID，已寫出的回應不可重寫。交易由 Manager 管理，DI Close 不負責提交或回滾。

### 回應與失敗語意

- 在 `transport/http` 內共用原有 Query／Command 流程。舊 JSON 入口維持原序列化。HTML 入口使用有界的成功渲染函式。框架持有 writer、狀態與操作 ID，按 `WithStatus` 傳送成功狀態。204 跳過渲染，HEAD 不送 body。其餘成功回 `text/html; charset=utf-8`。私人頁面套用 `AdminSecurityHeadersConfig` 和 `no-store`。不攔截已寫出的 JSON，不改 `NewPipeline` 的行為。
- 沿用 [WriteError、Problem Details](../transport/http/response.go) 及獨立的 Rejected 安全紀錄。不得輸出 SQL、DSN、實體路徑、模板原文、堆疊或跨租戶資訊。Commit Unknown 優先，回 503、`unknown` 與 operationId。確定已提交後若渲染出錯、超限或 panic，尚未寫出時回 500、`committed` 與 operationId。Query 渲染失敗不標 committed。已開始傳輸則只記錄結果，不得再寫第二份錯誤或暗示回滾。
- `WithIdempotencyHeader` 只取鍵。可重試 Command 由 Application 依 §14.2 將 Tenant、Scope、Principal、operation、key 和請求指紋交給既有交易內防重機制。保存能重建的業務結果，不儲存渲染頁面。重播與查詢須以目前權限驗證，授權先於重播。指紋不符回 409。Unknown 以原鍵對帳，查無結果不能宣稱已回滾。operationId 無法代替客戶端首次送出的 key。
- 預設 `CookieCredentials` 拒絕帶 Cookie 的 unsafe method。需要寫入的宿主由會話擁有者提供完成 CSRF 驗證的 extractor，使用 `AuthenticateCredential`。測試覆蓋同源有效、跨站、其他工作階段與缺權杖四種組合。不能只依賴 Origin 或 Sec-Fetch-Site，亦未提供正式 Cookie 生命週期或登入 UI。

## 六、交付順序與驗收

下表是本計畫的實作依賴與通過條件，正式排程及唯一需求映射由[里程碑規劃書](./panGOlin-framework_里程碑規劃書.md)維護。既有案例只是相容性基線，新增 Web 行為需另立案例。

| 順序 | 交付與驗收 |
|---|---|
| 1. 契約、Root 與資源 | 先更新實作規範、需求映射及對應失敗測試，再交付可選走訪和分離 Overlay。驗收非法圖零回呼、單次收集、無支援的自訂 Host 回錯、app.Run 與明示清單相容、四層回復、同名與結構衝突、封存後不可變、啟動中途失敗反序釋放。對照 A01、A02、A46。 |
| 2. 靜態檔 | 可單獨使用。驗收方法與前綴、拒絕與 next 次數、目錄與缺檔、MIME、HEAD、304／412／206／416、錯誤標頭、大小上限、可變檔更新、Windows 與 Linux 符號連結、路徑 fuzz。覆蓋 API、SPA、OIDC 探索、健康、即時通訊及已有根 Handler。 |
| 3. 模板 | 單頁無 Layout、MVC View、跨模組同名、Partial 多檔、宿主只換一檔、缺引用、跳脫、資料相依錯誤、超限、並行與開發更新。私有檔不得由 Static 或 SPA 下載。 |
| 4. HTML、MVC 與 Pages | 同一正式請求串起受限 DI、既有授權、UOW、渲染和停機。驗收跨租戶及 Scope 衝突、401／403／400／413／422、撤權重播、讀寫模式、204、HEAD、非預設成功碼、路由衝突、取消、panic、提交前後故障、Unknown、斷線和單次清理。對照 A08、A13–15、A19、A42、A46、A48、A75。 |
| 5. 發行相容性 | 純 API、只開 Static、只開 View、只開 Page、只開 MVC、混合 SPA 分別驗收。涵蓋兩個生成 Profile 及 replacement contract。執行公開 API、依賴與 ArchGuard、race、覆蓋率、文件範例、適用的真三庫交易整合及累積回歸。 |

**交付檔案同步。** 公開 API 新增也會影響 [contracts.py](../scripts/contracts.py) 的 `go doc -all` 快照，審查規範與差異後才明示更新 `tests/contract/api.json`，不得以重凍掩蓋破壞性變更。[template_bundle.py](../scripts/template_bundle.py) 包含 kernel、transport 的非測試 Go、SQL 和 README，不自動帶入 HTML／CSS。UI 資產由外部套件或宿主嵌入。正式交付須同步產生 runtime bundle、manifest 並執行 `--check`，驗證生成專案可建置。補齊套件 README、AGENTS 索引、站點教學、相容性及遷移說明。原型只保留在隔離工作樹，正式測試按[目錄指南](../docs/guides/repository-layout.md)歸入對應套件和跨套件驗收，不以編譯覆蓋取代正式測試。
