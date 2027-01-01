# 統一分頁、Keyset SQL 與強型別 Query DTO

本例使用公開 API 串接 `application/paging`、`persistence/database` 與 `transport/http`，示範：

1. 使用 `application/paging` 進行有界正規化、綁定 tenant／module 的 cursor 編解碼、跨租戶重放拒絕，以及顯式零反射 `paging.MapPage`。
2. 在不讓 `persistence/database` 反向 import `application/paging` 的前提下，透過 `EntityMeta.Select(...).OrderBy(...).After(...).Page(...)` 產生方言中立的 keyset SQL。
3. 使用 `transport/http.DecodeQuery[Req]` 解碼並驗證查詢／路徑 DTO，並由 `VersionedRouter` 自動編譯 OpenAPI 3.1 參數與回應 Schema。

前置條件是倉庫指定版本的 Go，以及本機 Framework checkout。從倉庫根目錄執行：

```powershell
Set-Location examples/basics
go run ./paging-dto
```

預期輸出：

```text
page1=2 has_more=true page2=1 replay_rejected=true
keyset_sql_ok=true
decoded_org=acme decoded_limit=2 openapi_params_ok=true
```

完整程式位於 [main.go](main.go)。驗證方式：從倉庫根目錄執行 `python scripts/docs_examples.py`（在可連線 sumdb 的環境下）。
