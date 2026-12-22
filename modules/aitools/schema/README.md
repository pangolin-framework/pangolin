# `modules/aitools/schema`

零外部依賴的嚴格 JSON 解碼、正規化 JSON 與雙目標 JSON Schema（MCP 2020-12 / LLM Strict）編譯套件。

## 責任與邊界

- 供 `modules/aitools` 與工具定義者共用，絕不匯入 `transport/http`、`modules/ai`、`modules/mcp` 或任何外部 SDK。
- 核心實作位於倉庫內部套件 `internal/jsonschema`，以利 `modules/ai` 在不依賴 `modules/aitools` 的前提下共用同一份 Schema 與嚴格解碼規則。
- 拒絕空白輸入、頂層 `null`、重複鍵與 Unicode `SimpleFold` 碰撞鍵、未知欄位與尾隨 JSON token；編譯期拒絕 `any`、`map`、`chan`、`func`、遞迴環及未實作 `JSONSchemaProvider` 的自訂解碼型別。

## 公開 API

- `Compile[T]` / `CompileType`
- `DecodeStrict[T](raw, maxBytes)`
- `CanonicalJSON` / `CanonicalJSONBytes`
- `ValidateOutput`
- `JSONSchemaProvider`（結構型別介面，讓 ADR22 Value Object 無須匯入框架即可提供 Schema）

## 測試

```powershell
go test -count=1 ./modules/aitools/schema
```
