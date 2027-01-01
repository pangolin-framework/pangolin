# ADR29：統一分頁契約、強型別 Query DTO、OpenAPI 3.1 自動 Schema 與模組整合

- 狀態：Implemented on `feat/paging-dto-ergonomics`（待遠端三庫 PG／MySQL／SQLite 與 Linux `-race` CI 驗收）
- 關聯：ADR01、ADR14、ADR21、ADR26、ADR28

## 背景與問題

panGOlin 既有版本已在 `modules/apikey`、`modules/organization` 與 `persistence/database.QuerySpec` 提供部分分頁與查詢原語，但在跨層 DTO 與分頁上仍存在缺口：

1. 缺乏零內部依賴的通用分頁契約，各模組各自實作 limit/offset/cursor 邊界、排序白名單與防重放綁定。
2. `persistence/database.QuerySpec` 與 `EntitySelect` 缺少統一的 `DefaultMaxOffset` 上限與跨三庫方言中立的 lexicographic keyset continuation 原語（`KeysetAfter`／`After`）。
3. `transport/http` 缺乏嚴格的 HTTP 分頁查詢解析器、強型別 GET Query/Path DTO 解碼與自動 `Validate()`，也未從 `CommandEndpoint`／`TypedQueryEndpoint` 自動編譯 OpenAPI 3.1 DTO schema。
4. 多個內建模組（`identity`、`filemanagement`、`objectversioning`、`security/policy`、`platform/features`）以及 `--preset crud` 腳手架缺少統一且下推到 SQL 的分頁 API。

## 決策

### 1. 純標準庫分頁契約（`application/paging`）

新增 `application/paging` 作為全框架唯一通用分頁契約套件：

- 有界 Offset 與 Keyset Cursor 互斥（`PageRequest`、`Config.Normalize`、`NormalizedRequest`）。
- 泛型 `PageResult[T]`、`BuildPage`、`SlicePage`。
- 白名單排序解析（`SortSpec`／`ParseSortExpr`）。
- 綁定 tenant／scope／篩選條件與可選 HMAC 簽章的 Cursor 編解碼器（`Binding`、`EncodeCursor`／`DecodeCursor`），以及相容 `modules/apikey` v0.8.2 wire 格式的 `EncodeRawJSONCursor`／`DecodeRawJSONCursor`。
- 顯式零反射集合映射（`MapSlice`、`MapSliceErr`、`MapPage`、`MapPageErr`）。
- 明確維持既有非目標：**不引入反射 AutoMapper，也不提供萬用 `CrudAppService`**。

### 2. 資料庫原語與雙向依賴護欄（`persistence/database`、`tools/archguard`、`scripts/contracts.py`）

- `persistence/database` 新增 `DefaultMaxOffset = 10000`、`QuerySpec.MaxOffset`、`KeysetBound`、`WhereBuilder.KeysetAfter`（方言中立字典序 disjunction，避免 row-value 語法差異，並自動以 `TimestampParam` 處理 `time.Time`）、`QuerySpec.KeysetAfter` 與 `EntitySelect.After`。
- **禁止 `persistence/*` 反向 import `application` 或 `application/paging`**；由 Repository／Store Adapter 顯式轉換。
- 在 `tools/archguard` 與 `scripts/contracts.py` 同時強制 `PAGING_CONTRACT_PURITY`（`application/paging` 僅限 Go 標準庫，禁用內部套件、第三方依賴、`database/sql`、`database/sql/driver`、`net/http`）與 `PERSISTENCE_NO_APPLICATION_IMPORT`。

### 3. Transport 層 DTO Ergonomics 與 OpenAPI 3.1 自動 Schema（`transport/http`、`internal/jsonschema`）

- 新增 `ParsePageRequestRaw`、`ParsePageRequest` 與 `WriteError` 對 `paging.Err*` 的 HTTP 400 問題碼映射。
- 新增 `DecodeQuery[Req]`（嚴格查詢／路徑解碼、未知參數拒絕、切片上限與自動 `Validate() error` 回 422）與 `TypedQueryEndpoint[Req, Res]`（支援 `WithQueryDecodeOptions`、`WithResourcePolicy` 並維持 `ReadOnly` UOW）。
- `tools/archguard` 將 `TypedQueryEndpoint` 納入 `AUTHZ_ENDPOINT_REQUIRES_POLICY`，強制宣告 `WithPermission`／`WithPublicEntry`／`WithEntry`。
- 新增 `internal/jsonschema.CompileOpenAPI`／`CompileOpenAPIType`，由 `transport/http` 在 `VersionedRouter` 註冊 `CommandEndpoint`、`QueryEndpoint`、`TypedQueryEndpoint` 或顯式 `RouteMeta.{RequestBody,QueryParams,ResponseBody}` 時自動產生 OpenAPI 3.1 schema（支援 `map[string]any`、根層 slice／array 與未匯出匿名嵌入 struct 促進欄位，並持續 fail-closed 拒絕 channel／func／非字串 map key／循環型別）。

### 4. 100% 向後相容的模組整合與 `--preset crud` 升級

- `modules/apikey` 重構內部實作以重用 `application/paging` 與 `WhereBuilder.KeysetAfter`，同時完整保留既有匯出 API、錯誤哨兵、v0.8.2 raw base64url JSON cursor wire 格式與 binding 語意；`modules/organization` 重用 `paging.BuildPage`。
- 五個既有內建模組以選配 `Paged*Store` 介面（保留既有 Store 介面與 legacy fallback，零破壞性變更）補齊真實 SQL 分頁、MemoryStore 與 Cached 包裝層實作，並升級 HTTP handler 支援 `?cursor=`：
  - `modules/identity`（`AccountPageStore`、`ListAccountsPage`）
  - `modules/filemanagement`（`PagedStore`、`ListVisibleChildrenPage`、`ListTrashPage`）
  - `modules/objectversioning`（`PagedStore`、`ListPage`／`ListVersionsPage`）
  - `security/policy`（`PagedGrantStore`、`ListRolesPage`、`ListRoleAssignmentsPage`）
  - `platform/features`（`PagedEditionStore`、`ListEditionsPage`，批次 `IN` 載入 `edition_features`）
- `internal/scaffold/crud_preset.go`（`--preset crud`）升級產生 `List<Entity>Query`、`EntityMeta.Select(...).OrderBy(...).After(...).Page(...)`、`paging.MapPage`、`GET /<name>`（`TypedQueryEndpoint`）與涵蓋 Offset、Keyset Cursor、前綴篩選及跨租戶 cursor 重放拒絕的 `module_test.go`。
- `tests/portability/platform_test.go` 新增 `PagingPortability` 子測試，確保跨 PostgreSQL／MySQL／SQLite 行為一致。

`DecodeQuery` 和 `ParsePageRequestRaw` 遇到無效的百分比編碼或未跳脫的分號時，會拒絕整個查詢並回傳 HTTP 400，即使允許未知參數也一樣。OpenAPI 3.1 將 `[]byte` 表示為 `contentEncoding: base64` 的字串，`[N]byte` 保留固定長度陣列。遞迴指標、切片和 map 會使 schema 編譯失敗。版本路由會在掛載 handler 前完成 schema 驗證，修正後可以用相同路徑重試。

## 品質標準與後續

- 新增 `FuzzPagingCursorAndSortExpr`、`FuzzDecodeQueryAndParsePageRequest`、對抗式負向測試、併發測試與 `application/paging` benchmark 並登錄於 `tests/quality/standard.json`。
- 所有新增／修改框架 production package 維持原始 statement coverage ≥ 90.00%。
- 本機已完成靜態契約、ArchGuard、單元／覆蓋率、fuzz 冒煙、SQLite portability、`--preset crud` 腳手架驗證；真實 PostgreSQL 18.7／MySQL 8.4 三庫與 Linux `-race` 將於 GitHub Actions CI 完整執行。
