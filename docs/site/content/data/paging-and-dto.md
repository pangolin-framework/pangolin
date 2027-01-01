---
title: 統一分頁契約、Keyset SQL 與強型別 Query DTO
sidebar_label: 分頁與 Query DTO
description: 使用純標準庫 application/paging、persistence/database keyset 原語與 transport/http TypedQueryEndpoint 實作有界 Offset／Keyset Cursor 分頁、顯式零反射 DTO 映射與 OpenAPI 3.1 自動 Schema。
---

# 統一分頁契約、Keyset SQL 與強型別 Query DTO

:::tip[New in v0.12.0]
本頁介紹統一分頁契約 `application/paging`、`persistence/database` Keyset SQL 原語、`transport/http` `TypedQueryEndpoint` 與 OpenAPI 3.1 自動 DTO Schema（ADR29）。
:::

panGOlin Framework 以三個職責嚴格分離的套件提供完整的分頁與 DTO ergonomics（設計決策見 ADR29），並明確維持兩項非目標：**不引入反射 AutoMapper，也不提供萬用 `CrudAppService`**。

## 1. 純標準庫分頁契約（`application/paging`）

`github.com/pangolin-framework/pangolin/application/paging` 僅依賴 Go 標準庫（由 `PAGING_CONTRACT_PURITY` 強制把關，禁止匯入內部套件、第三方依賴、`database/sql`、`database/sql/driver` 與 `net/http`）：

- **有界 Offset 與 Keyset Cursor 互斥**：`PageRequest` 經 `Config.Normalize` 正規化為 `NormalizedRequest`（預設 `DefaultLimit`、`MaxLimit`、`DefaultMaxOffset = 10000`）；同時傳入 `Offset > 0` 與 `Cursor` 會 fail-closed 回傳 `paging.ErrModeConflict`。
- **防重放綁定 Cursor**：使用 `paging.NewBinding().Add(...).Digest()` 綁定租戶、Scope 與篩選條件；`EncodeCursor`／`DecodeCursor` 支援可選 HMAC 簽章並以常數時間比對，跨租戶或跨篩選重放回傳 `paging.ErrCursorMismatch`。需要相容舊版無簽章 base64url JSON 格式（如 `modules/apikey` v0.8.2）時，可使用 `EncodeRawJSONCursor`／`DecodeRawJSONCursor`。
- **白名單排序**：`ParseSortExpr` 僅接受 `AllowedSorts` 內宣告的欄位並拒絕重複鍵。
- **泛型分頁與顯式零反射映射**：透過 `BuildPage`／`SlicePage` 產出 `PageResult[T]`（`Items`、`Total`、`Limit`、`Offset`、`NextCursor`、`HasMore`），再以 `MapSlice`／`MapSliceErr`／`MapPage`／`MapPageErr` 顯式轉換為 DTO。

## 2. 資料庫原語與依賴邊界（`persistence/database`）

`persistence/database` **禁止反向匯入 `application` 或 `application/paging`**（由 `PERSISTENCE_NO_APPLICATION_IMPORT` 把關）；由各 Repository／Store Adapter 顯式轉換：

- `DefaultMaxOffset = 10000` 與 `QuerySpec.MaxOffset` 限制深層 Offset。
- `WhereBuilder.KeysetAfter(bounds...)` 與 `EntitySelect.After(bounds...)` 產生跨 PostgreSQL／MySQL／SQLite 方言中立的字典序 disjunction，避免 row-value 語法差異，並自動以 `TimestampParam` 轉換 `time.Time` 值。
- `QuerySpec.KeysetAfter` 與 `Offset > 0` 互斥，且必須嚴格對應排序前綴並通過 `AllowedSorts`。

## 3. Transport 解析、強型別 DTO 與 OpenAPI 3.1（`transport/http`）

- `ParsePageRequestRaw`／`ParsePageRequest` 嚴格解析 `limit`、`offset`、`cursor` 與 `sort`；`WriteError` 自動將 `paging.Err*` 映射為 HTTP `400` 具體錯誤碼。
- `DecodeQuery[Req]` 嚴格解碼 `query`／`path` struct tag（支援嵌入 `paging.PageRequest`、未知參數拒絕、切片上限與自動執行 `Validate() error` 回 HTTP `422`）。
- `TypedQueryEndpoint[Req, Res]` 於唯讀 UOW 執行查詢並支援 `WithQueryDecodeOptions`、`WithResourcePolicy`；`tools/archguard` 已將其納入 `AUTHZ_ENDPOINT_REQUIRES_POLICY`。
- `VersionedRouter` 註冊 `CommandEndpoint`、`QueryEndpoint`、`TypedQueryEndpoint` 或顯式 `RouteMeta.{RequestBody,QueryParams,ResponseBody}` 時，會由 `internal/jsonschema.CompileOpenAPIType` 自動產生 OpenAPI 3.1 Schema（支援 `map[string]any`、根層 slice／array 與未匯出匿名嵌入 struct 促進欄位，並持續 fail-closed 拒絕 channel／func／非字串 map key／循環型別）。

### 精簡使用範例

完整可執行範例見 `examples/basics/paging-dto/main.go`（執行 `go -C examples/basics run ./paging-dto`）：

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type bookCursor struct {
	CreatedAt time.Time `json:"t"`
	ID        string    `json:"i"`
}

func buildNextPageQuery(ctx context.Context, meta *database.EntityMeta[struct{}], after bookCursor) (string, []any, error) {
	return meta.Select("id", "title", "created_at").
		OrderBy("created_at", true).
		OrderBy("id", false).
		After(
			database.KeysetBound{Field: "created_at", Desc: true, Value: after.CreatedAt},
			database.KeysetBound{Field: "id", Desc: false, Value: after.ID},
		).
		Page(21, 0).
		Build(ctx, database.PostgresDialect)
}

func mapBooksPage[D any, R any](page paging.PageResult[D], fn func(D) R) paging.PageResult[R] {
	return paging.MapPage(page, fn)
}
```

## 4. 內建模組與 `--preset crud` 整合

- `modules/apikey` 與 `modules/organization` 已重用 `application/paging` 與 `WhereBuilder.KeysetAfter`，同時完整保留既有公開 API 與 `apikey` v0.8.2 cursor wire 格式。
- 以下五個內建模組新增選配 `Paged*Store` 介面（保留既有 Store 介面與 legacy fallback），支援真實 SQL 分頁、Memory／Cached 包裝與 HTTP `?cursor=`：
  - `modules/identity`（`AccountPageStore`、`ListAccountsPage`）
  - `modules/filemanagement`（`PagedStore`、`ListVisibleChildrenPage`、`ListTrashPage`）
  - `modules/objectversioning`（`PagedStore`、`ListPage`／`ListVersionsPage`）
  - `security/policy`（`PagedGrantStore`、`ListRolesPage`、`ListRoleAssignmentsPage`）
  - `platform/features`（`PagedEditionStore`、`ListEditionsPage`，批次 `IN` 載入 `edition_features`）
- `pangolin module add <name> --preset crud --depends persistence,authorization` 直接產生具 `List<Entity>Query`、`EntityMeta` keyset `ListPage`（`MaxLimit: 101`）、`paging.MapPage`、`GET /<name>`（`TypedQueryEndpoint`）與分頁防重放測試的完整垂直切片。

`DecodeQuery` 和 `ParsePageRequestRaw` 遇到無效的百分比編碼或未跳脫的分號時，會拒絕整個查詢並回傳 HTTP 400，即使允許未知參數也一樣。OpenAPI 3.1 將 `[]byte` 表示為 `contentEncoding: base64` 的字串，`[N]byte` 保留固定長度陣列。遞迴指標、切片和 map 會使 schema 編譯失敗。版本路由會在掛載 handler 前完成 schema 驗證，修正後可以用相同路徑重試。
內建列表會拒絕格式錯誤的查詢及重複的分頁純量參數。檔案子項目游標上限為 4096 bytes，請原樣回傳 `NextCursor`。`SlicePage` 在高限額下仍以剩餘筆數限制切片範圍。OpenAPI 將 nil 位元組切片表示為 `null`，空切片表示為空字串，並將 `json:",string"` 的數值及布林欄位表示為字串。

## 下一步

- 搭配複雜查詢條件與篩選器：**[資料查詢與篩選（Data Filtering）](data-filtering-and-queries.md)**。
- 透過 CLI 直接產生含分頁 DTO 的 CRUD 模組：**[新增模組：`pangolin module add`](../reference/cli-module.md)**。
