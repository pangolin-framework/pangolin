# Middleware 與 Options 整合測試

驗證 Root 強型別啟動設定（`kernel/options`）、`transport/http` 原生中介組裝（`Application` / `Build` / `BuildAround` / `BindService` / `BindHandler`）、真實 SQLite UOW 交易提交與回滾、32 併發存取，以及官方中介（`ClientMiddleware`、`ratelimit.Middleware`、`propagation.Middleware`、`features.RequireFeatureMiddleware`、`i18n.Middleware`）的順序語意與安全標頭隔離。

執行：

```powershell
go test -count=1 ./tests/integration/middleware
```
