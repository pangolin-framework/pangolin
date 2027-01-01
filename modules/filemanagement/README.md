# modules/filemanagement

Virtual file and directory tree built on `platform/blob` with single-table `fm_entries` (`4960008_filemanagement.sql`), case-insensitive sibling uniqueness (`active_name_key`), non-transactional streaming uploads with short-UOW hard quota reservations (`403 QUOTA_EXCEEDED`), MIME magic-header / malware validation hook, zero-copy directory moves/renames, and trash with `rootsOnly` subtree collapse & batch restore.

### Upgrading existing directory trees

An entry linked to a parent outside its tenant or scope is detached to the root of its own scope. Its ID, children, blob and quota remain unchanged. On a name collision the detached entry gets a unique `recovered-` name. PostgreSQL and MySQL use the versioned 4959999 preflight before the scoped foreign key (requiring the default out-of-order mode and a migration account able to see all rows) and compute the canonical length-prefixed SHA-256 `active_name_key` so `uq_fm_active_name` immediately enforces uniqueness. SQLite uses 4960017 after the write guards and adds `uq_fm_active_root_name` to enforce DB-level uniqueness for active ready root entries (including recovered rows). Check with `go test ./modules/filemanagement/database -run TestRegressionFileUpgrade` and `go test -tags=integration ./tests/portability -run TestRealThreeDatabasesFileManagementDirtyUpgrade`.

## 分頁列表

`ListVisibleChildrenPage(ctx, parentID, paging.PageRequest)` 與 `ListTrashPage(ctx, rootsOnly, paging.PageRequest)` 透過選配 `PagedStore` 介面（由 `modules/filemanagement/database` 實作）在 SQL 層分頁，分別依 `(kind DESC, normalized_name ASC, id ASC)` 與 `(deleted_batch_at DESC, id ASC)` 排序；`rootsOnly=true` 使用可攜式 `NOT EXISTS` 過濾，裝載 `VisibilityFilter` 時以有界批次掃描避免不可見項目洩漏進 `Items` 或 `Total`。既有未實作 `PagedStore` 的自訂 Store 自動 fallback 至 `paging.SlicePage`。

`ListVisibleChildrenPage` accepts up to 4096 bytes per children cursor, including JSON escaping and base64 expansion of a 255-byte name. Pass `NextCursor` back unchanged. Other cursor limits are unchanged. See `TestChildrenCursorRoundTrip`.
