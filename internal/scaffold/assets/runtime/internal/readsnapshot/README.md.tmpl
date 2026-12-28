# internal/readsnapshot

內部輔助套件，透過 `kernel/ambient`（package-private `ambient.Var[*entry]`）在 `context.Context` 中傳遞同一個 `*sql.DB` 與同一租戶的進行中唯讀快照 `*sql.Tx`。

## 責任與邊界

- 僅依賴 Go 標準庫（`context`、`database/sql`、`sync/atomic`）與 `kernel/ambient`。
- 供 `security/scope/hierarchy`、`modules/organization` 與 `tenancy/database` 在無活躍 UOW 時沿用同一條唯讀交易連線，避免並行請求或 `MaxOpen = 1` 連線池互等死鎖，並確保跨層祖先與租戶成員檢查讀取一致的快照。
- 不同 `*sql.DB` 或不同租戶不會互相沿用；交易結束時呼叫 `end()` 會立即標記為失效。
- 透過 `Slot()` 搭配 `uow.AttachSlot` 註冊，使 `uow.Detach`、`RequiresNew` 與 `identity.Impersonate` 自動清除。

## 測試

```powershell
go test -race -count=1 -cover ./internal/readsnapshot
```
