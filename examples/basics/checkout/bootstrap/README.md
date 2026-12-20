# 結帳組裝

在 `examples/basics` 執行 `go run ./checkout`，或以 `go run ./checkout -serve` 手動操作[結帳 API](../README.md)。

- [run.go](run.go) 的 `Run` 與 `Serve` 共用 `serve`。它把 HTTP 根模組與 `WorkGroup` 交給 `app.Run`，等 `OnReady` 才送出示範請求或印出監聽網址。
- [checkout.go](checkout.go) 的 `CheckoutModule` 註冊資料庫、儲存庫、事件匯流排、工作單元管理器、會員查詢和折扣政策。命令和查詢以 `Operation` 註冊，只匯出 `application.Confirmation` 和 `application.Inquiry`。本機事件依優先序 10 寫入收據，20 檢查收據。資料庫建構子提供關閉連線池的清理函式。
- [server.go](server.go) 的 `HTTPModule` 以 `DependsOn` 宣告直接依賴。啟動時建立路由，每個授權與輸入驗證都通過的請求才開啟 DI 操作範圍、取得 Handler。停機時先停止接收新工作、等待處理中的請求，再關閉伺服器，由容器釋放資料庫。

從 `examples/basics` 執行 `go test -v ./checkout/bootstrap`。[http_test.go](http_test.go) 透過 HTTP 核對回應與收據資料。[module_test.go](module_test.go) 用 `app.Roots` 提供帶有清理計數的資料庫建構子，檢查正常停機與監聽失敗時都只關閉一次，並驗證缺少模組依賴、私有服務可見性與操作範圍。
