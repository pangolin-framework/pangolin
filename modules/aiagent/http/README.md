# `modules/aiagent/http`

將 `modules/aiagent` 的啟動串流與核准恢復操作投影為 SSE HTTP 端點的橋接套件。

## 責任與邊界

- 唯一同時匯入 `modules/aiagent` 與 `transport/http` 的橋接套件；應依 ADR24 §7 掛載於通用 `SecurityHeaders` 鏈之外。
- 透過 `http.NewResponseController(w).SetWriteDeadline(time.Time{})` 解除宿主預設 `WriteTimeout`，避免長連線 SSE 被腰斬。
- 錯誤回應透過 `transport/http.WriteError` 輸出 RFC 9457 Problem Details。

## 測試

```powershell
go test -count=1 ./modules/aiagent/http
```
