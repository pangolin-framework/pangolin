# 結帳用例

[ports.go](ports.go) 定義對外公開的 `Confirmation.Run` 與 `Inquiry.Get`。[結帳模組](../bootstrap/checkout.go) 分別把 `NewCheckout` 和 `NewOrders` 綁到這兩個介面。模組內的 `OrderReader` 只負責讀取摘要。

`NewCheckout` 接受工作單元、`domain.OrderRepository`、會員查詢、折扣政策與事件佇列。入口先授權再傳入有效情境。`Run` 將查詢、確認、保存及入列放在同一個工作單元，錯誤交由管理器處理。依賴的建立與釋放歸組裝層。從 `examples/basics` 執行 `go test ./checkout/...` 驗證完整流程。

`Checkout.Run` 拒絕加入既有交易，透過 `CommandResult` 在根提交後回傳結果。`Orders.Get` 透過 `OrderReader` 在唯讀交易查詢，不直接存取 SQL。
