# `modules/ai/openai`

選配可發布 Go 子模組，將官方 `github.com/openai/openai-go/v4` Responses API 封裝為 `modules/ai` 中立能力介面。

## 責任與邊界

- 實作 `ai.Generator`、`ai.Streamer`、`ai.StructuredGenerator` 與 `ai.Compactor`（含 `context_management` 自動門檻與顯式 `Compact`）。
- 絕不對外曝露任何 `openai-go` 型別；API Key 透過 `keyring.SecretBytes` 傳入並預設拒絕非 HTTPS BaseURL。
- 根模組 `go.mod` 不引入 OpenAI SDK。

## 測試

```powershell
go -C modules/ai/openai test -count=1 ./...
```
