# transport/http/pages

將明確宣告的多方法 Page Handler 綁定於單一路徑樣式，單向呼叫父套件 `transport/http` HTML Endpoint 工廠與 `Application`。不反射掃描檔案、不依檔名開路由、不自建中介堆疊、UOW 或 HTTP Server。

## 公開 API

- Handler 建構：`Get[Res]`、`Post[Req, Res]`、`ScopedGet[PageType, Res]`、`ScopedPost[PageType, Req, Res]`。
- `New(Page) (http.Handler, error)`：分派 `GET`/`HEAD`、`POST`、`PUT`、`PATCH`、`DELETE`；未註冊方法回傳 `405 Method Not Allowed` 與固定順序的 `Allow` 標頭。
- `NewRouter(reservedPrefixes...)`、`Add(Page)`、`Routes()`、`Mount(target *pghttp.Application, groupLocal...)`、`Build()`：以**無方法路徑**註冊於 `ServeMux`，避免僅支援 `GET` 的頁面收到 `POST` 時落入 `/` 而不是 `405`。

## 驗證

```powershell
go test -count=1 -cover ./transport/http/pages
```
