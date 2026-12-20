# 本機 HTTP 示範

`Prepare` 建立範例資料。`Authorize` 將本機示範憑證對應到店員或唯讀使用者，並逐次綁定 `shop` 租戶。`Member` 提供固定會員。`CheckReceipt` 讓 `O-8` 故意失敗。`Run` 只透過 HTTP 操作，依狀態碼分開解析成功與錯誤回應，並以 GET 核對結果。`HTTPModule.Stop` 關閉伺服器，容器釋放資料庫。從 `examples/basics` 執行 `go test ./checkout/...` 驗證。
