# `modules/ai`

供應商中立的 AI 模型能力介面、中立 Model IR 與結構化決策執行器（`ai.Decide[T]`）。

## 責任與邊界

- 零外部第三方 SDK 依賴；不匯入 `modules/aitools`、`modules/aiagent`、`modules/aiworkspace`、`modules/mcp` 或 `transport/http`。
- 具體供應商 Adapter 位於獨立選配子模組（例如 `modules/ai/openai`）。
- 結構化決策失敗（拒絕、截斷、不完整、Schema 不符、嚴格解碼失敗或取消）一律回傳明確錯誤，絕不回傳零值 `T` 作為有效結果。

## 主要公開 API

- 能力介面：`Generator`、`Streamer`、`StructuredGenerator`、`Compactor`（選配）
- 中立 IR：`Message`、`ContentPart`、`ToolCall`、`ToolResult`、`ToolSpec`、`Usage`、`FinishReason`
- 結構化決策：`NewDecisionSchema[T]`、`Decide[T]`
- Root 模組：`NewModule`（透過 `kernel/options.Add[Settings]` 註冊）

## 測試

```powershell
go test -count=1 ./modules/ai
```
