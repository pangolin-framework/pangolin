# transport/http

共用入口機制，不認識 Bookstore 模型。先在外層驗證身分、Tenant、Scope 與入口 Policy，再使用 `Command(manager, callback)`。它擁有一個頂層可寫交易，僅在 Within 確認提交後序列化並寫 2xx；傳入已有 UOW 的 context 會拒絕，避免 Required 子範圍提早回覆。

`WriteError` 輸出安全 Problem Details。Unknown 優先於 timeout，503 附 `outcome=unknown` 與 operationId，不提供無條件重試保證。提交後序列化失敗為 500／committed；傳輸失敗保留 operationId 日誌，不改寫 DB 結果。

串流連線使用沒有 UOW 的 context；每次資料庫工作各呼叫 `StreamOperation`，操作結束立即釋放交易，不能返回 cursor。寫入串流操作可在自己的 Application Command 內建立短範圍，另以協定確認結果。完整授權、重播及冪等仍由應用政策處理。

`NewPipeline(PipelineOptions)` 將 Authenticate → ResolveTenant → ResolveScope → Entry → body 大小／Decode → Within → ResourcePolicy → Work 固定為可驗證順序。Timeout、MaxBodyBytes 及所有必要 Port 啟動時必填；每階段保留已驗證的 context。拒絕與業務回滾後的 Rejected callback 走獨立安全日誌，callback 故障不改寫交易結果。查詢使用短唯讀 UOW，寫入使用 Command；body DTO 的 owner 必須另以 `scope.MatchOwner` 驗證，不能由 body 決定授權。

提交後自訂 MarshalJSON 返回錯誤或 panic 都保留 committed／operationId，Outcome Unknown 優先於任何一般錯誤分類。可識別安全錯誤與支援 `HTTPStatus()/Code()` 的已分類錯誤映射為安全 Problem Details，不直接輸出 cause。

資源與 CleanupTimeout／HookTimeout 由 UOW Manager 管理，本 package 不關閉 DB。驗證：`go test ./transport/http`、`go test -tags=integration ./tests/integration/uow ./tests/integration/isolation`。

## 可擴充身分驗證

PipelineOptions.AuthenticateCredential 接受完整 identity.Credential，通常接 identity.Pipeline.AuthenticateCredential；Credentials 負責 HTTP 擷取，未指定時使用 BearerCredentials。既有 Authenticate 保留 token-string Bearer 入口，兩種驗證模式必須擇一；舊模式拒絕其他 Credential.Kind。

OneCredential 組合多個 extractor，每次請求最多接受一份憑證。非空但格式錯誤、重複 Authorization、重複指定 Cookie、同時提供多個來源或驗證失敗都拒絕，不猜測另一種身分。Bearer scheme 大小寫不敏感。

CookieCredentials 只接受存在的命名 Session Cookie，限 GET／HEAD／OPTIONS；unsafe method 回 COOKIE_UNSAFE_METHOD。Session 模組可提供完成 CSRF 驗證的 extractor，並自行管理 Cookie 安全屬性與 Session 狀態。沒有 Cookie 的 Bearer POST 不受 Cookie extractor 影響。

Challenge／Pending 分別映射 AUTHENTICATION_CHALLENGE_REQUIRED／AUTHENTICATION_PENDING，不繼續 ResolveTenant／Scope／Use Case。擴充契約與生命週期見 [Identity](../../security/identity/README.md)；完整 MFA／OIDC／Device Login 流程由各模組提供。

## 泛型 Endpoint Factory、ProblemError 與 ServerParticipant

- `NewEndpoints(EndpointConfig)` 在啟動期綁定一次共用元件（`Timeout`、`MaxBodyBytes`、`Manager`、`Authenticate`／`AuthenticateCredential`、`Credentials`、`ResolveTenant`、`ResolveScope`、`Authorize`、`Rejected`），搭配 `CommandEndpoint[Req, Res]` 與 `QueryEndpoint[Res]` 直接產出 `http.Handler`，免去每條路由於請求期重建 `Pipeline` 與手動 `any` 轉型。沿用與 `Pipeline` 相同的嚴格順序與安全護欄，內建嚴格 JSON 解碼（`DisallowUnknownFields`、拒絕 trailing tokens、可選 `Validate() error` 自動回 `422 VALIDATION_FAILED`），並支援 `WithPermission`、`WithEntry`、`WithStatus`、`WithIdempotencyHeader`、`WithResourcePolicy[Req]`、`WithResourceCheck`、`WithTimeout`、`WithMaxBodyBytes`；未設定任何入口檢查或缺少 `Authorize` 時啟動拒絕（fail-closed）。
- `NewProblemError(status, code, cause)` 提供標準 `*ProblemError`（實作 `HTTPStatus() int`、`Code() string`、`Unwrap() error`），直接對接 `WriteError`，不洩漏內部 cause。
- `NewServerParticipant(work, extra...)` 提供內建 `runtime.Participant` 實作，支援 `Attach(*http.Server)`、`Add(extra...)`、`Wrap(http.Handler)`，統一處理關閉 Keep-Alive、停止 WorkGroup 接入與有界 Drain／Cancel。

## 反向代理信任、安全標頭、嵌入式 SPA、單租戶 Preset 與 API 版本控管

- **Trusted Proxy（`NewClientResolver` / `ClientMiddleware` / `ClientFromContext`）**：驗證可信代理 CIDR 後由右至左剝離 `X-Forwarded-For`（或回退 `X-Real-IP`），產出不可偽造的 `ClientInfo`（含 `IP`、`DirectIP`、`Trusted`、`Scheme`、`Host`）並存入私有 `ambient.Var`。非可信來源一律忽略轉發標頭。
- **安全標頭（`SecurityHeaders` / `DefaultSecurityHeadersConfig` / `AdminSecurityHeadersConfig`）**：預設套用 strict CSP、`X-Content-Type-Options: nosniff`、`Referrer-Policy`、`X-Frame-Options: DENY`、HTTPS HSTS；管理端預設額外附加 `Cache-Control: no-store` 與 `Referrer-Policy: no-referrer`。
- **嵌入式 SPA 伺服（`NewSPAHandler`）**：建於 `io/fs.FS`（相容 `*kernel/vfs.Overlay` 與 `embed.FS`），支援 History API fallback、`index.html` `no-cache` + ETag、content-hashed 資源 `immutable` cache，並嚴格排除 API 與缺失 chunk 路徑不回退 HTML。
- **單租戶模式（`SingleTenantResolvers` / `WithSingleTenant`）**：直接對接 `tenancy.SingleTenant`，免除每條路由的 Tenant／Scope Hint 處理，同時對偽造外來 `X-Tenant-ID`／`X-Scope-*` 標頭維持 fail-closed。
- **API 版本控管（`NewVersionedRouter` / `VersionGroup`）**：支援同服務並存多版本前綴路由、群組與單路由層級的 RFC 9745 `Deprecation` / RFC 8594 `Sunset` / `Link` 標頭、`HandleUnversioned` 保護框架內建端點不受影響，以及依版本分組產出 OpenAPI 3.1 文件（`OpenAPIDocuments` / `OpenAPIHandler`）。

## 排空與 WebSocket

`ServerParticipant.Wrap` 在 Quiesce 後拒絕新請求，回 503 Problem Details、`SERVICE_DRAINING`、`Retry-After: 1`。這只適用於已到達 handler 的請求。listener 已關閉時，用戶端可能直接收到連線錯誤。

升級成功後可在 handler 內登記 `runtime.BeforeCancel(r.Context(), notify)`。在 notify 內設定寫入期限並送出 WebSocket close 1001（`server shutdown`），避免與一般資料寫入競爭。參見 框架原始碼的 `transport/http/shutdown_test.go`。網路已中斷時無法保證送達。

`http.Server.Shutdown` 不追蹤 hijack 連線。保持 Wrap handler 到連線釋放後才返回。若轉交給 goroutine，需先在獨立、已登記的 WorkGroup 以服務生命週期 context 呼叫 Enter，並用該 work 登記通知。取消時關閉連線以解除讀取阻塞，最後呼叫 done。

## 選配原生 Middleware 組裝與 DI 綁定（v0.9.0）

- `NewApplication()` / `NewApplicationWithRuntime(rt)` 提供純選配的原生 `func(http.Handler) http.Handler` 組裝器，不反向 import `platform/*` 或業務模組，預設不掛載任何中介或安全標頭。
- 兩條路徑分離：`BuildAround(existing)` 直接包裝既有 mux、`VersionedRouter` 或協定伺服器（僅允許全域 `Use`，拒絕混用自建路由或群組，保留既有 404/405/redirect）；`Build()` 依「全域 → 外群組 → 內群組 → 單路由 → Handler」組裝新路由（`Group` 僅繼承中介、不拼接路徑），封存一次且失敗不發布半成品。
- DI 綁定：`BindService[Owner, T]` 與 `BindHandler[Owner, T]` 在模組 `Configure` 期註冊 Operation 綁定（缺相依於 `Seal` 即報錯，不公開裸 `UseService[T]`）。宿主呼叫回傳閉包時才將其掛入鏈。請求於 admission 後開一個 `Operation` scope（經私有 `ambient.Var[di.Scope]` 傳遞），無論成功、短路、取消、panic 或清理錯誤皆以 `context.WithoutCancel` defer 關閉。
- 受保護 `Pipeline`／`Endpoints` 維持 `Authenticate → ResolveTenant → ResolveScope` 固定順序；`ServerParticipant.Wrap` 維持最外層。詳細順序與五模組安全標頭相容建議見 [Middleware 與 Options 指南](../../docs/guides/middleware-and-options.md)。

## 選配 HTML Endpoint 與 Web 子套件（v0.9.0）

- `HTMLRenderer[Res]`、`HTMLQueryEndpoint[Res]`、`HTMLCommandEndpoint[Req, Res]`、`ScopedHTMLQueryEndpoint[Action, Res]`、`ScopedHTMLCommandEndpoint[Action, Req, Res]`、`WithMaxHTMLBytes` 與 `WithScopeCleanupTimeout`：與既有 JSON `QueryEndpoint`／`CommandEndpoint` 共用同一套 admission、嚴格輸入解碼、UOW 與安全錯誤處理，不反向匯入子套件。
- Scoped 變體僅在 admission 與輸入驗證通過後才開啟單一 `Operation` DI Scope，並於結束／取消／panic 時以有界 `context.WithoutCancel` defer 關閉。
- `Command` 提交確認後渲染失敗／panic／超限（尚未送出標頭時）回 `500` 問題回應並保留 `outcome: "committed"` 與 `operationId`；`Query` 渲染失敗不標 `committed`；`UOW_COMMIT_UNKNOWN` 回 `503`、`unknown` 且不渲染；`204` 跳過渲染，`HEAD` 不送 body。
- 搭配子套件：[webassets](webassets/README.md)、[staticfiles](staticfiles/README.md)、[views](views/README.md)、[mvc](mvc/README.md)、[pages](pages/README.md)；完整說明見 [MVC、Pages 與模組 Web 資源指南](../../docs/guides/mvc-pages-web-resources.md)。

## 分頁解析、強型別 Query DTO 與 OpenAPI 3.1 DTO Schema

- `ParsePageRequestRaw(r)` 與 `ParsePageRequest(r, cfg)` 嚴格解析 `limit`、`offset`、`cursor` 與 `sort`（支援重複 `?sort=` 與逗號分隔），失敗回傳 400 Problem Details 並包裝 `ErrValidation` 與對應 `paging.Err*`；`WriteError` 直接將 `paging.Err*` 映射為 400。
- `DecodeQuery[Req](r, opts...)` 與 `TypedQueryEndpoint[Req, Res](ep, handler, opts...)` 支援 `query:"name[,required][,csv]"`、`path:"name[,required]"`、內嵌／命名 `paging.PageRequest`、`time.Time`、`encoding.TextUnmarshaler`、指標與有界切片；預設拒絕未知參數、重複純量參數與非空 body，並自動執行 `Req.Validate()`（失敗回 `422 VALIDATION_FAILED`）。支援 `WithResourcePolicy[Req]` 與 `WithQueryDecodeOptions`。
- `CommandEndpoint`、`QueryEndpoint`、`TypedQueryEndpoint` 自動附帶型別中繼資料，註冊到 `VersionGroup.Handle` 時透過 `internal/jsonschema.CompileOpenAPIType` 產生 OpenAPI 3.1 `requestBody`、`parameters` 與 success `responses` schema；亦可用 `RouteMeta.{RequestBody,QueryParams,ResponseBody}` 顯式覆寫。未提供 DTO 的既有路由輸出維持不變。

`DecodeQuery` 和 `ParsePageRequestRaw` 遇到無效的百分比編碼或未跳脫的分號時，會拒絕整個查詢並回傳 HTTP 400，即使允許未知參數也一樣。OpenAPI 3.1 將 `[]byte` 表示為可為 `null` 的 Base64 字串（`contentEncoding: base64`），空切片產生空字串，`json:",string"` 的數值與布林欄位產生字串，`[N]byte` 保留固定長度陣列。遞迴指標、切片和 map 會使 schema 編譯失敗。版本路由會在掛載 handler 前完成 schema 驗證，修正後可以用相同路徑重試。
