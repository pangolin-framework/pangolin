# MVC、Pages 與模組 Web 資源使用指南

本指南說明 panGOlin 0.9.0-dev 新增的純選配 Web 資源與伺服器渲染組裝能力：`kernel/runtime` 單次走訪、`transport/http/webassets` 雙分離 Overlay、`transport/http/staticfiles` 靜態檔 middleware、`transport/http/views` 隔離模板引擎、`transport/http` HTML Endpoint，以及 `transport/http/mvc` 與 `transport/http/pages`，並示範如何搭配 `kernel/options` 與 `transport/http.Application`。

## 1. 依賴方向與獨立選配原則

- `transport/http/staticfiles`、`transport/http/views`：僅依賴 Go 標準庫，可完全獨立於 DI、UOW 或路由器使用。
- `transport/http/webassets`：僅依賴 `kernel/vfs` 與標準庫。
- `transport/http`：不反向匯入任何子套件；`HTMLQueryEndpoint`、`HTMLCommandEndpoint` 與 `ScopedHTML*` 共用既有 JSON Endpoint 的 admission、嚴格輸入驗證、UOW 與錯誤路徑。
- `transport/http/mvc`、`transport/http/pages`：單向呼叫父套件工廠與 `Application`，不自建 middleware 堆疊、UOW 或 HTTP Server。
- 未啟用時不收集資源、不開目錄、不掛路由、不替換任何 API Handler 或 middleware。

## 2. 模組資源與四層覆寫（`webassets`）

UI 模組可選擇實作：

```go
Resources() (id string, fsys fs.FS, err error)
```

- `owner` 一律由宿主（`StartRootWithVisitor` 或 `Collector.Add`）決定，模組只能宣告符合 `^[a-z][a-z0-9-]*$` 的穩定 ID。
- 固定四層優先序（低 → 高）：**模組預設 → 單一可選主題 → 宿主 → 明示開發根**。
- 合成後分為兩個完全隔離的 `*vfs.Overlay`：
  - `Bundle.Public()`：`modules/{id}/...` 及站台根靜態檔。
  - `Bundle.Templates()`：`Views/{id}/...` 與 `Pages/{id}/...`。
- 疊加前逐層檢查重複 ID/owner、未知模組覆寫、特殊檔、大小寫變體根目錄（如 `views`、`Modules`）、跨層檔案／目錄／祖先衝突與大小寫不敏感別名碰撞。
- 開發期覆寫請使用 `webassets.OpenDevRoots(cfg)` 為每個授權目錄分別建立互不重疊的 `os.OpenRoot`，禁止將共同父目錄交給 `os.DirFS` 或 `fs.Sub`。由外層組裝者在啟動失敗或停止時呼叫 `Close()`（冪等、反序）。

## 3. 與 `kernel/options` 整合

三個純值設定 struct 皆實作 `Clone()` 與 `Validate()`，可直接透過 `kernel/options.Add[T]` 註冊：

- `staticfiles.Settings`（`DefaultSettings()`、`Config(fsys)`）
- `views.Settings`（`DefaultSettings()`、`Config(fsys, entries, funcs)`）
- `webassets.DevRootsConfig`（`PublicDir`、`ViewsDir`、`PagesDir`）

在 `app.Run` 啟動期間，順序固定為：`options.Add` 物化 → DI `Seal` → `RootVisitor` 單次走訪 → `StartupChecks` → `Start` → `Ready`。

## 4. 與 `transport/http.Application` 整合

- `staticfiles.New(cfg)` 直接回傳 `func(http.Handler) http.Handler`，可掛入 `app.Use(...)`、`app.BuildAround(...)` 或 `/` 終端。若外層已設定 `Cache-Control: no-store`，`staticfiles` 連同 Go 1.27 `http.ServeContent` 的 `416` 回應都會保留該標頭。
- `mvc.Router.Mount(group, ...)` 與 `pages.Router.Mount(group, ...)` 可掛在只服務頁面的群組上（套用 `SecurityHeaders(AdminSecurityHeadersConfig())`、`i18n.Middleware`、`ratelimit.Middleware` 或 `BindService`），讓 `/api/`、`/.well-known/`、`oidcserver`、`/livez`、`/readyz`、`realtime`（SignalR）與 `/app/`（SPA）維持隔離不受通用標頭干擾。
- `ServerParticipant.Wrap` 維持最外層負責 admission 與 `503 SERVICE_DRAINING`／`Retry-After: 1`。
- `pages.Router` 以無方法路徑註冊於 `ServeMux`，避免僅支援 `GET` 的頁面收到 `POST` 時落入 `/` 而不是 `405`。

## 5. HTML Endpoint、CSRF 與失敗語意

- `ScopedHTMLQueryEndpoint` 與 `ScopedHTMLCommandEndpoint` 僅在 admission 與輸入驗證通過後才開啟單一 `Operation` DI Scope，並以有界 `context.WithoutCancel` defer 關閉。
- `Command` 確認提交後渲染失敗、panic 或超限（尚未送出標頭時）回 `500` 問題回應，含 `outcome: "committed"` 與 `operationId`；`Query` 渲染失敗不標 `committed`；`UOW_COMMIT_UNKNOWN` 維持 `503`、`unknown` 且不執行渲染。
- `204` 跳過渲染，`HEAD` 不送 body。
- 預設 `CookieCredentials` 拒絕帶 Cookie 的 unsafe method；需要 Cookie 寫入的宿主須由 session 擁有者透過 `AuthenticateCredential` 與 `OneCredential` 注入已完成 CSRF 驗證的 extractor。

## 6. 相容性與回退

- 所有既有 `Host`、`RootHost`、`module.Runtime`、`module.Module`、`runtime.Options`、`EndpointConfig`、`PipelineOptions`、`SPAConfig` 與 JSON Endpoint 簽章與行為完全不變。
- 生成宿主 `internal/scaffold/assets/common/internal/app/app.go.tmpl` 已封住 Ready 前 accept 的視窗（`Start` 內僅 `Listen`，`StartRoot` 成功後才 `Serve`）。
- 回退時移除 `WithRootVisitor`、`webassets`、`staticfiles`、`views`、`mvc`、`pages` 掛載即可，無 schema 遷移或資料回填。
