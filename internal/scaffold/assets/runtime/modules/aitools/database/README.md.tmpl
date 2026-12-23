# `modules/aitools/database`

官方三資料庫（PostgreSQL / MySQL / SQLite）`aitools.ApprovalStore` 持久化實作與遷移 `4950001_aitools_approvals.sql`。

## 責任與邊界

- 透過 `persistence/database` 方言中立介面實作；在活動 UOW 內自動透過 `database.Current(ctx)` 加入交易。
- PostgreSQL 遷移啟用 `ENABLE` + `FORCE ROW LEVEL SECURITY`，限定 `pangolin_app` 僅可存取目前 `(app.tenant_id, app.scope_kind, app.scope_id)` 的核准紀錄。
- `Transition` 以 `revision` 樂觀鎖與選填 `claim_token` fencing 確保並發認領只有單一勝者。
- 參數欄位 `encrypted_args` 由上層透過 `security/keyring.EnvelopeEncryptor` 搭配 `aitools.ApprovalAAD` 加密保存。

## 測試

```powershell
go test -count=1 ./modules/aitools/database
```
