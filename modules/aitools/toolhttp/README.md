# `modules/aitools/toolhttp`

單向將 Operation-First `aitools.QueryDef` / `CommandDef` 投影為 `transport/http` Handler 的橋接套件。

## 責任與邊界

- 唯一同時匯入 `modules/aitools` 與 `transport/http` 的橋接套件；**`transport/http/endpoints.go` 零修改**。
- `QueryHandler` / `CommandHandler` 僅接受 `ExecutionManaged`，直接呼叫既有的 `web.QueryEndpoint` / `web.CommandEndpoint`。
- `SelfManagedQueryHandler` / `SelfManagedCommandHandler` 服務 `ExecutionSelfManaged` 操作，保留相同認證、租戶、Scope、權限、嚴格解碼與 Problem Details 錯誤映射，但不預開外層 UOW，避免雙重 UOW 或 `UOW_BUSY`。

## 測試

```powershell
go test -count=1 ./modules/aitools/toolhttp
```
