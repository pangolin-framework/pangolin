# ADR25：MVC、Pages、靜態檔、隔離模板與模組 Web 資源

- **狀態**：Accepted（0.9.0-dev，依[規劃書](../../design/panGOlin-framework_MVC%20及%20Pages%20與模組%20Web%20資源規劃書.md)）
- **影響範圍**：`kernel/runtime`、`kernel/app`、`transport/http`、`transport/http/webassets`、`transport/http/staticfiles`、`transport/http/views`、`transport/http/mvc`、`transport/http/pages`、`internal/scaffold`

## 決策

1. **獨立選配與單向依賴**：靜態檔、模板、MVC、Pages 與 Web 資源各自獨立選配，未啟用時不收集資源、不開目錄、不掛路由、不更動既有 JSON API 或 `Application` 預設行為。`staticfiles` 與 `views` 僅依賴 Go 標準庫；`webassets` 僅依賴 `kernel/vfs` 與標準庫；`transport/http` 絕不反向匯入子套件；`mvc` 與 `pages` 單向呼叫父套件 Endpoint 工廠，不自建 middleware 堆疊、UOW 或 HTTP Server。
2. **雙分離 Overlay 與逐層衝突檢查**：`webassets` 由單一宣告清單與四層固定優先序（模組預設 → 單一可選主題 → 宿主 → 明示開發根）產生完全分離的公開（`modules/{id}/...`）與模板（`Views/{id}/...`、`Pages/{id}/...`）兩個 `*vfs.Overlay`，並在呼叫 `vfs.BuildOrdered` 前逐層走訪驗證 ID、重複、未知模組覆寫、特殊檔、檔案／目錄／祖先衝突與大小寫別名碰撞，確保被遮蔽的錯誤不會漏檢。
3. **開發根獨立 `os.OpenRoot` 隔離**：禁止將共同父目錄經 `os.DirFS` 或 `fs.Sub` 視為公開／私有隔離邊界。`webassets.OpenDevRoots` 針對各設定目錄檢查不重疊後，分別呼叫 `os.OpenRoot` 並以反序、冪等 `Close` 釋放；開發模式停用不可變快取與 ETag 快取。
4. **Root 單次走訪與 Options／Middleware 整合**：新增 `runtime.StartRootWithVisitor`、`runtime.VisitingRootHost`、`runtime.RootVisitor` 與 `app.WithRootVisitor`，於 `options` 物化及 DI `Seal` 之後、`StartupChecks` 之前依拓撲順序單次走訪，保留既有 `Host`／`RootHost`／`StartRoot` 契約。`staticfiles.Settings`、`views.Settings`、`webassets.DevRootsConfig` 為純值 struct（提供 `Clone`／`Validate`），可直接以 `kernel/options.Add[T]` 註冊。`staticfiles.New` 回傳原生 `func(http.Handler) http.Handler`；`mvc.Router.Mount` 與 `pages.Router.Mount` 可直接掛入 `transport/http.Application` 群組。
5. **共用 HTML Endpoint 流程與 Go 1.27 `416` 標頭保護**：`HTMLQueryEndpoint`、`HTMLCommandEndpoint` 與 `ScopedHTML*` 變體與既有 JSON Endpoint 共用同一條 admission、嚴格輸入解碼、UOW 與錯誤路徑；Scoped 變體僅在驗證通過後才開單一 `Operation` DI Scope，並於結束／取消／panic 時以有界 `context.WithoutCancel` defer 關閉。`Command` 提交後渲染失敗或超限回 `500` 問題回應並保留 `outcome: "committed"` 與 `operationId`；`UOW_COMMIT_UNKNOWN` 維持 `503`、`unknown` 且不渲染。`staticfiles` 在偵測到外層已設定 `Cache-Control: no-store` 時包覆 `ResponseWriter`，防止 Go 1.27 `http.ServeContent` 於 `416` 移除嚴格快取標頭。
6. **CSRF 邊界與路由防遮蔽**：保留 `CookieCredentials` 拒絕帶 Cookie unsafe method 的預設邊界；需要 Cookie 寫入的宿主須由 session 擁有者透過 `AuthenticateCredential` + `OneCredential` 注入完成 CSRF 驗證的 extractor。`pages.Router` 以無方法路徑註冊多方法分派 Handler，避免僅支援 `GET` 的頁面收到 `POST` 時落入 `/` 而不是 `405`。
7. **生成宿主 Ready 視窗封口**：`internal/scaffold/assets/common/internal/app/app.go.tmpl` 在 `Start` 內僅執行 `net.Listen` 綁定，於 `runtime.StartRoot` 完成 `Ready` 後才啟動 `server.Serve(listener)`，避免 `Ready` 前即接受請求；未啟動的 listener 由 `Stop` 關閉。

## 回退

- 移除 `WithRootVisitor`、`webassets`、`staticfiles`、`views`、`mvc`、`pages` 掛載並恢復原路由即可；無資料庫 schema 遷移或資料回填。
