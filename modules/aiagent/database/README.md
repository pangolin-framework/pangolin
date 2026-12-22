# `modules/aiagent/database`

官方三資料庫（PostgreSQL / MySQL / SQLite）`modules/aiagent` 三層儲存 Adapter 與遷移 `4950002_aiagent.sql`。

## 責任與邊界

- 實作 `conversations`、`messages`、`runs`、`tool_calls`、`provider_contexts` 五張 `ScopeAware` 資料表，全數包含 `(tenant_id, scope_kind, scope_id)`。
- PostgreSQL 遷移對五張表全面啟用 `ENABLE` + `FORCE ROW LEVEL SECURITY` 與 `pangolin_app` 隔離政策。
- 透過 `persistence/database.Current(ctx)` 感知活動 UOW，並以 `revision` 樂觀鎖 CAS 防止並發寫入覆蓋。

## 測試

```powershell
go test -count=1 ./modules/aiagent/database
```
