# 結帳 HTTP 入口

`Routes` 接收 `Authorize` 和下一個 HTTP Handler，設定 5 秒期限、驗證憑證與輸入。[HTTP 模組](../../bootstrap/server.go) 在操作範圍內解析 `*api.Handler`，由 DI 將 `application.Confirmation` 和 `application.Inquiry` 傳給 `NewHandler`。從 `examples/basics` 執行 `go run ./checkout -serve`。[範例操作](../../README.md)有可直接使用的請求。

- `POST /orders/{id}/checkout` 依路徑的訂單編號結帳，提交後回傳 200。`GET /orders/{id}` 使用唯讀交易查詢，額外回傳收據數量。
- 兩者都需要 Bearer 憑證，只接收格式為 O- 加 1 至 12 位數字的訂單編號，拒絕查詢參數與請求本文。會員資格與金額由伺服器決定。
- `respond` 保留錯誤鏈，讓 `WriteError` 產生 Problem Details 與交易結果。`HTTPModule.Stop` 關閉伺服器，容器負責釋放連線池。

從 `examples/basics` 執行 `go test -v ./checkout/bootstrap` 可測試實際 HTTP 請求、錯誤格式和收據回滾。公開示範憑證不能用於正式部署。
