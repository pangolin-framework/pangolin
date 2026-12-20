# 訂單與收據儲存

`NewOrders` 與 `Receipts` 使用目前資料庫的方言，所有查詢都限制擁有者。`Load` 關閉明細游標並核對迭代錯誤。`Save` 只更新確認後的根，原版號不符時回報版本衝突。`Record` 在目前交易寫入收據，錯誤傳回事件匯流排。[結帳模組](../bootstrap/checkout.go) 將 `NewOrders` 註冊為 Singleton，供 `domain.OrderRepository` 與 `application.OrderReader` 共用。容器管理連線池的生命週期。從 `examples/basics` 執行 `go test ./checkout/...` 驗證 SQLite 流程。

`Orders.Summary` 依相同擁有者查詢訂單和收據，主鍵限制每張訂單最多一張收據。查無訂單時回傳 `domain.ErrNotFound`。
