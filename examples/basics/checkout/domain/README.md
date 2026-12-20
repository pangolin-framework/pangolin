# 結帳領域模型

`RestoreOrder` 保留既有版本並複製明細。`Order.Confirm` 只在數量、金額和會員資料符合規則時推進版本並回傳 `OrderConfirmed`。`ErrInvalid` 與 `ErrConfirmed` 可用 `errors.Is` 判斷。`OrderRepository` 由外層實作。此層不持有 SQL 連線或事件匯流排。

在 `examples/basics` 執行 `go test ./checkout/domain` 可單獨驗證領域規則。
