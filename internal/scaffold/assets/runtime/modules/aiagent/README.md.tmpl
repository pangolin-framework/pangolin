# `modules/aiagent`

供應商中立的多輪 AI Agent 執行器、三層儲存分離 Port、撤權安全壓縮與有界事件串流。

## 責任與邊界

- 零外部 SDK 依賴；不匯入 `transport/http`、`openai-go` 或 `modelcontextprotocol/go-sdk`。
- 三層儲存分離：`ConversationStore`（中立可閱讀歷史真源）、`RunStore`（Run 狀態與循序工具呼叫）、選配 `ProviderContextStore`（綁定 `(Provider, Model, AuthRevision, PolicyVersion, ContextRevision)` 的可失效壓縮快照）。
- 零長交易鐵律（`INV-AI-006`）：模型呼叫、壓縮與外部工具等待核准期間嚴禁持有活動 UOW。
- 支援純對話模式（免工具服務）與工具核准暫停／恢復模式（已完成工具不重做）。

## 測試

```powershell
go test -count=1 ./modules/aiagent/...
```
