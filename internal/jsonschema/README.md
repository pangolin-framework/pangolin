# internal/jsonschema

框架內部嚴格 JSON Schema 編譯與解碼核心。供 `modules/aitools/schema` 共用，提供無第三方相依的 Schema 產生、嚴格物件限制與未知欄位拒絕。

OpenAPI 3.1 將 `[]byte` 表示為可為 `null` 的 Base64 字串（`contentEncoding: base64`），空切片產生空字串，`json:",string"` 的數值與布林欄位產生字串，`[N]byte` 保留固定長度陣列。遞迴指標、切片和 map 會使 schema 編譯失敗。
