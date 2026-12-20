# 書店結帳

在 v0.9.0 開發版倉庫根目錄，使用專案 Go 工具鏈執行下列命令。程式每次建立獨立的記憶體 SQLite，結束後資料不保留，無需外部服務。

```sh
cd examples/basics
go run ./checkout
go test -v ./checkout/...
```

預期結帳輸出

```text
O-7 committed status=confirmed version=2 discount=100 due=900 receipts=1
O-7 already-confirmed status=confirmed version=2 discount=100 due=900 receipts=1
O-8 receipt-failed status=draft version=1 discount=0 due=0 receipts=0
```

## 透過 HTTP 操作

`go run ./checkout` 在隨機的本機連接埠啟動 HTTP 服務。用戶端對三次結帳分別送出 POST 和 GET，印出結果後關閉服務。若要手動操作，在 `examples/basics` 執行 `go run ./checkout -serve`，另開終端機執行以下命令。Windows PowerShell 可使用 `curl.exe`。

```sh
curl -i -X POST -H "Authorization: Bearer demo-clerk" http://127.0.0.1:18089/orders/O-7/checkout
curl -i -H "Authorization: Bearer demo-reader" http://127.0.0.1:18089/orders/O-7
curl -i -X POST -H "Authorization: Bearer demo-clerk" http://127.0.0.1:18089/orders/O-7/checkout
curl -i -X POST -H "Authorization: Bearer demo-clerk" http://127.0.0.1:18089/orders/O-8/checkout
curl -i -H "Authorization: Bearer demo-reader" http://127.0.0.1:18089/orders/O-8
```

`O-7` 第一次確認回 200，重複確認回 409。`O-8` 的收據檢查刻意失敗，回 500。回應中的 `code=RECEIPT_CHECK_FAILED` 指出原因，`transactionCode=UOW_ROLLBACK_ONLY` 表示交易無法提交，`outcome=rolled_back` 確認最終結果。再次 GET 仍為草稿且收據數為零。公開的 `demo-clerk` 和 `demo-reader` 僅供本機練習，後者只能讀取。若連接埠被占用可加 `-port 0`，依印出的網址操作。按 Ctrl+C 停止。

## 組裝與請求生命週期

1. [main.go](main.go) 按啟動參數選擇自動或常駐模式。[bootstrap/run.go](bootstrap/run.go) 都用同一個 HTTP 根模組呼叫 `app.Run`。
2. [bootstrap/server.go](bootstrap/server.go) 的 `HTTPModule.DependsOn` 直接依賴 `CheckoutModule`。[bootstrap/checkout.go](bootstrap/checkout.go) 註冊共用服務，透過 `module.As` 和 `Export` 公開 [Confirmation 和 Inquiry](application/ports.go)。儲存庫與資料庫只供結帳模組內部使用。
3. `Routes` 完成授權和輸入檢查後，`scopedHandler` 才建立操作範圍。DI 將兩個用例注入 `api.NewHandler`。POST 和 GET 各自開啟工作單元，請求結束後關閉操作範圍。
4. 停機時先停止接收新工作，等待現有請求結束，再停止 HTTP 服務。容器負責呼叫資料庫建構子提供的清理函式。

## 從入口開始讀

| 位置 | 讀法 |
|---|---|
| `transport/http/orders.go` | 解析 Bearer 憑證、呼叫授權介面、驗證訂單編號及轉換 JSON 和 Problem Details。 |
| `application/query.go` | 透過 `OrderReader` 在唯讀交易查詢訂單及收據。 |
| `application/checkout.go` | `Checkout.Run` 在同一個可寫工作單元載入訂單、查會員、確認訂單、保存並將事件入列。 |
| `domain/` | `order.go` 定義聚合根、明細與事件。`quantity.go` 驗證數量，`discount.go` 判斷會員折扣，`repository.go` 只宣告讀寫介面。 |
| `infrastructure/` | `Orders` 實作儲存庫，`Receipts.Record` 依事件寫入收據。兩者都使用回呼傳入的 context。 |
| `bootstrap/` | `newBus` 註冊收據寫入和故障示範。結帳用例與 `newWorkUnits` 共用同一個匯流排。 |
| `internal/demo/` | 建立範例資料、提供固定店員和會員、模擬收據檢查失敗，用 HTTP 用戶端重新查詢每一筆交易的結果。 |

`bootstrap/module_test.go` 檢查模組相依、私有服務可見性、操作範圍和啟動失敗清理。`bootstrap/http_test.go` 送出實際 HTTP 請求，另查收據表核對結果。`domain/order_test.go` 只測領域規則和重建行為。`main_test.go` 透過 `bootstrap.Run` 驗證整個流程。`O-8` 在寫入收據後刻意失敗，確認訂單與收據同時回滾。

複製到其他使用相同框架版本的 Go 模組時，保留整個 `checkout/` 目錄，將各檔案的 `example.com/pangolin-basics/checkout/` 換成自有模組路徑加 `/checkout/`，再執行 `go mod tidy`。正式入口需完成驗證、授權及範圍綁定，改用實際會員查詢和遷移，移除示範用的故障注入。完整導讀見[書店結帳實戰](../../../docs/site/content/domain/checkout.mdx)。
