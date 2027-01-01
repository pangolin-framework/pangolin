# modules/objectversioning

FK-free explicit-operation object snapshot versioning (`Commit`/`Publish`/`Restore`), canonical JSON + SHA-256 deduplication, `CollectionKey` key-aligned RFC 6902 diff, generic `Reconciler[T, K]`, named labels, pins, As-Of queries, and protected retention pruning.

## 分頁列表

`Service.ListPage(ctx, objectType, objectID, paging.PageRequest)` 依 `number DESC` 提供有界 Offset／Keyset Cursor 分頁，cursor 綁定 scope 與目標物件。實作選配 `PagedStore` 的 `modules/objectversioning/database` 直接於 SQL 分頁；既有自訂 Store 自動 fallback 至 `ListVersions` + `paging.SlicePage`。HTTP 端點同時支援 `limit`、`offset` 與 `cursor`（互斥）並回傳 `has_more`／`next_cursor`。
