# transport/http/mvc

以明確註冊的 Go Controller 動作建立 ServeMux 路由，單向呼叫父套件 `transport/http` HTML Endpoint 工廠與 `Application`。不反射掃描方法、不依檔名開路由、不自建中介堆疊、UOW 或 HTTP Server。

## 公開 API

- 動作建構：`Query[Res]`、`Command[Req, Res]`、`ScopedQuery[Controller, Res]`、`ScopedCommand[Controller, Req, Res]`。
- `NewRouter(reservedPrefixes...)`：以完整路徑或區段邊界保護保留前綴（例如 `/api` 擋住 `/api` 與 `/api/...`，不影響 `/apiv2`）。
- `Add(Route)`：驗證 `Owner`、允許的 HTTP 方法、合法絕對樣式、非 nil `Handler`／`Local` middleware、保留前綴衝突與重複 `(Method, Pattern)`。
- `Mount(target *pghttp.Application, groupLocal...)`：掛入宿主 `Application` 或其群組（例如掛有 `SecurityHeaders(AdminSecurityHeadersConfig())`、`i18n.Middleware` 或 `BindService` 的群組），由 `Application.Build()` 執行真實 `ServeMux` 衝突檢查。
- `Build() (http.Handler, error)`：建立獨立 `http.Handler`，並將 `ServeMux` 重複／歧義轉為 `*RouteError`。

## 驗證

```powershell
go test -count=1 -cover ./transport/http/mvc
```
