# `UOW_COMMIT_UNKNOWN` 錯誤映射與冪等對帳

本例在無需 Docker 的 SQLite 環境下注入兩種模糊提交故障，完整示範：

1. **情境 A（資料庫已 Commit，但回應瞬間斷線）**：`application.CommandResult` 回傳 `uow.ErrCommitUnknown`，`transport/http.WriteError` 映射為 HTTP `503` Problem Details（`code=UOW_COMMIT_UNKNOWN`、`outcome=unknown`），後續透過新唯讀 UOW 呼叫 `idempotency.Store.Query` 對帳得到 `succeeded` 與原結果。
2. **情境 B（Commit 逾時未落盤）**：同樣回傳 `uow.ErrCommitUnknown`，以原 key 對帳查無紀錄時回傳 `unknown`——**查無紀錄不等於已確認回滾**，絕不可盲目重跑非冪等寫入。

前置條件是倉庫指定版本的 Go，以及本機 Framework checkout。從倉庫根目錄執行：

```powershell
Set-Location examples/basics
go run ./commit-unknown
```

預期輸出：

```text
scenario_a_err_commit_unknown=true http_status=503 outcome=unknown reconciled_state=succeeded payload={"orderId":"O-101","status":"created"}
scenario_b_err_commit_unknown=true reconciled_state=unknown
```

完整程式位於 [main.go](main.go)。驗證方式：從倉庫根目錄執行 `python scripts/docs_examples.py`。
