---
title: API 版本控管與 OpenAPI（VersionedRouter）
sidebar_label: API 版本與 OpenAPI
description: 學習如何使用 transport/http.VersionedRouter 註冊版本化 API 群組、在改版時並存新舊版本並送出 RFC 9745 Deprecation / RFC 8594 Sunset 標頭，以及直接從真實路由提供與匯出各版本 OpenAPI 3.1 文件。
---

> **你在架構中的位置**：`HTTP 入口 →` **`[ transport/http.VersionedRouter（版本前綴 + 棄用標頭 + OpenAPI 匯出）]`** `→ 各版本 Handler / 未版本化健康檢查`
>
> **前置建議**：先閱讀[HTTP 請求管線與 Endpoints](http-and-audit.md)與[反向代理信任與安全標頭](http-hardening.md)。

:::tip[New in v0.3.0]
`transport/http.VersionedRouter` 是 **v0.3.0** 新增的 API 版本路由與 OpenAPI 3.1 分組生成工具，完全以**應用程式實際註冊的路由**作為單一真相來源。
:::

## 為什麼需要 `VersionedRouter`？

當對外 API 開始服務行動 App 或外部客戶後，直接原地修改 `/api/books` 的欄位格式會立即破壞既有整合。`VersionedRouter` 提供三項標準化能力：
1. **清楚的版本隔離**：每個版本自動掛載前綴（預設 `/api/<name>`，亦可自訂 `Prefix`），且每個回應自動附上 `API-Version` 標頭。
2. **平台端點不受影響**：透過 `HandleUnversioned` 註冊的 `/livez`、`/readyz`、`/metrics` 永遠保持原路徑，不加版本前綴也不帶棄用標頭。
3. **程式碼即 OpenAPI 真相來源**：`OpenAPIDocuments`、`OpenAPIHandler` 與 `WriteOpenAPIFiles` 直接從已註冊的路由與 `RouteMeta` 生成各版本的 OpenAPI 3.1 JSON，絕不與真實路由脫節。

---

## 1. 建立版本化路由（`Group` 與 `HandleUnversioned`）

新專案起步時，只需宣告第一個版本群組（例如 `v1`）並註冊業務端點與健康檢查端點：

```go title="建立 VersionedRouter 並註冊 v1 業務路由與未版本化健康檢查 ✅"
package main

import (
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildV1Router(listBooksV1, getBookV1, livez, readyz http.Handler) (*transport.VersionedRouter, error) {
	vr := transport.NewVersionedRouter()

	// 1. 註冊不受版本影響的平台健康檢查端點（不加 /api/v1 前綴）
	vr.HandleUnversioned("GET /livez", livez)
	vr.HandleUnversioned("GET /readyz", readyz)

	// 2. 宣告 v1 群組（Prefix 留空預設為 "/api/v1"）
	v1, err := vr.Group(transport.APIVersion{Name: "v1"})
	if err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books", listBooksV1, transport.RouteMeta{
		Summary:     "列出書籍",
		OperationID: "listBooksV1",
		Tags:        []string{"books"},
	}); err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books/{id}", getBookV1, transport.RouteMeta{
		Summary:     "查詢單一書籍",
		OperationID: "getBookV1",
		Tags:        []string{"books"},
	}); err != nil {
		return nil, err
	}

	return vr, nil
}
```

---

## 2. 新增新版本並標記舊版棄用（`Deprecation` / `Sunset` / `Link`）

當未來需要進行破壞性欄位調整、推出 `v2` 並讓 `v1` 進入過渡期時：
1. 新增 `v2` 群組並註冊新的 Handler；
2. 在原本的 `v1` 群組（或個別路由的 `RouteMeta`）補上 `Deprecated`、`DeprecatedAt`、`SunsetAt` 與 `DeprecationLink`：

```go title="並存 v1（標記棄用與退場日期）與新版 v2 ✅"
package main

import (
	"net/http"
	"time"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildCoexistingV1AndV2(listV1, listV2 http.Handler) (*transport.VersionedRouter, error) {
	vr := transport.NewVersionedRouter()

	// 既有 v1：標記棄用與預計退場日期
	// 呼叫 /api/v1/books 時，回應會自動帶上：
	//   API-Version: v1
	//   Deprecation: @1782864000
	//   Sunset: Wed, 30 Jun 2027 00:00:00 GMT
	//   Link: <https://docs.example.com/migrations/v1-to-v2>; rel="deprecation"
	deprecatedAt := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	sunsetAt := time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	v1, err := vr.Group(transport.APIVersion{
		Name:            "v1",
		Deprecated:      true,
		DeprecatedAt:    &deprecatedAt,
		SunsetAt:        &sunsetAt,
		DeprecationLink: "https://docs.example.com/migrations/v1-to-v2",
	})
	if err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books", listV1, transport.RouteMeta{Summary: "List books (v1)"}); err != nil {
		return nil, err
	}

	// 新版 v2：承接新的回應格式與路由
	v2, err := vr.Group(transport.APIVersion{Name: "v2"})
	if err != nil {
		return nil, err
	}
	if err := v2.Handle(http.MethodGet, "/books", listV2, transport.RouteMeta{Summary: "List books (v2)"}); err != nil {
		return nil, err
	}

	return vr, nil
}
```

> **單一路由覆寫**：如果只想棄用 `v1` 底下的某一支端點而不是整個 `v1` 版本，只要把 `Deprecated`／`SunsetAt`／`DeprecationLink` 寫在該路由的 `RouteMeta` 上即可，不影響同版本的其他端點。

---

## 3. 從真實路由提供與匯出 OpenAPI 3.1 文件

因為 `VersionedRouter` 已經掌握每個版本實際註冊的所有路由與棄用中繼資料，你可以同時用兩種方式輸出 OpenAPI 3.1 JSON：

### 方式 A：執行期透過 HTTP 提供（`OpenAPIHandler`）

```go title="掛載依版本分組的 OpenAPI 3.1 HTTP 端點 ✅"
func mountOpenAPIEndpoint(vr *transport.VersionedRouter) {
	// 自動依實際註冊的版本提供：
	//   GET /openapi/v1.json（僅含 v1 路由與棄用標記）
	//   GET /openapi/v2.json（僅含 v2 路由）
	// 未註冊的版本自動回 404，且 /livez、/readyz 不會混入業務 API 文件。
	vr.HandleUnversioned("GET /openapi/", vr.OpenAPIHandler(transport.OpenAPIInfo{
		Title:       "Bookstore API",
		Description: "Bookstore service HTTP API",
	}))
}
```

### 方式 B：在建置期／CI 直接從真實路由匯出靜態 JSON 檔（`WriteOpenAPIFiles`）

需要把 OpenAPI JSON 交給 Swagger UI、前端 TypeScript SDK 生成器或 API 變更審查時，只要在專案自己的匯出工具（例如 `cmd/openapi` 或啟動參數 `--export-openapi`）呼叫 `vr.WriteOpenAPIFiles`：

```go title="直接從應用程式的 VersionedRouter 匯出各版本 OpenAPI JSON 檔 ✅"
func exportOpenAPIFiles(vr *transport.VersionedRouter, outDir string) ([]string, error) {
	// 依目前程式碼實際註冊的版本，寫出 <outDir>/v1.json、(<outDir>/v2.json ...)
	return vr.WriteOpenAPIFiles(outDir, transport.OpenAPIInfo{
		Title:       "Bookstore API",
		Description: "Bookstore service HTTP API",
	})
}
```

---

## 4. 常見誤區

- **❌ 誤區：把 `/livez`、`/readyz` 註冊在 `v1.Handle` 底下**
  健康檢查與 Prometheus `/metrics` 屬於平台運維端點，不應隨業務 API 版本變動或帶上 `Deprecation` 標頭，請一律使用 `vr.HandleUnversioned`。
- **❌ 誤區：另外手寫靜態 OpenAPI 檔案跟真實路由分開維護**
  手寫檔案很快就會與實際程式碼漂移；透過 `VersionedRouter` 註冊路由並以 `OpenAPIHandler` 或 `WriteOpenAPIFiles` 輸出，才能確保各版本文件永遠與實際路由一致。自 `v0.8.0` 起，`VersionedRouter` 亦會在註冊期攔截正規化後的 OpenAPI 路徑碰撞，並支援於 `RouteMeta` 指定 `SuccessStatus`、`Responses`、`OpenAPIPath` 與 `ExcludeFromOpenAPI`。

## 下一步

- 準備固定版本依賴或規劃跨版本安全升級？接著閱讀 **[選擇版本與安全升級指南](../reference/upgrading.md)**。


---

## 5. 全模式 API 版本控管（`Path` / `Query` / `Header`）

`v0.10.0` 新增 `NewVersionedRouterWithConfig(VersionRouterConfig)`（既有 `NewVersionedRouter()` 維持純 `Path` 相容）：

- 支援 `VersionLocationPath`、`VersionLocationQuery`（預設 `api-version`）與 `VersionLocationHeader`（預設 `X-API-Version`）單選或三合一併用，並自動於無版本基礎路徑雙掛同一受保護 Handler（啟動期攔截首段路徑撞名）。
- 多來源版本不一致時 fail-closed 回傳 `400 AMBIGUOUS_API_VERSION`；未知版本回傳 `400 UNSUPPORTED_API_VERSION` 並附 `API-Supported-Versions`（純 `Path` 模式維持 `404`）。
- 未指定版本策略 `UnspecifiedPolicy` 支援 `UnspecifiedReject`（預設）、`UnspecifiedAssumeVersion` 與 `UnspecifiedAssumeLatestActive`。
- 啟用 `Header` 時自動附加 `Vary: <HeaderName>`；`OpenAPIDocuments` 依 `PrimaryLocation` 去重輸出單一正規路徑。

---

## 6. 自動編譯 DTO OpenAPI 3.1 Schema

透過 `VersionedRouter` 註冊 `CommandEndpoint`、`QueryEndpoint`、`TypedQueryEndpoint` 時（或於 `RouteMeta` 顯式指定 `RequestBody`、`QueryParams`、`ResponseBody`），框架會自動呼叫 `internal/jsonschema.CompileOpenAPIType` 產生對應的請求體、查詢／路徑參數與回應 Schema（支援 `map[string]any`、根層 slice／array 與未匯出匿名嵌入 struct 促進欄位，並持續 fail-closed 拒絕 channel、func、非字串 map key 與循環型別）。詳見 [統一分頁契約、Keyset SQL 與強型別 Query DTO](../data/paging-and-dto.md)。
