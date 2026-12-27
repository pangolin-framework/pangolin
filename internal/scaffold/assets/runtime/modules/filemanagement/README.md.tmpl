# modules/filemanagement

Virtual file and directory tree built on `platform/blob` with single-table `fm_entries` (`4960008_filemanagement.sql`), case-insensitive sibling uniqueness (`active_name_key`), non-transactional streaming uploads with short-UOW hard quota reservations (`403 QUOTA_EXCEEDED`), MIME magic-header / malware validation hook, zero-copy directory moves/renames, and trash with `rootsOnly` subtree collapse & batch restore.

### Upgrading existing directory trees

An entry linked to a parent outside its tenant or scope is detached to the root of its own scope. Its ID, children, blob and quota remain unchanged. On a name collision the detached entry gets a unique `recovered-` name. PostgreSQL and MySQL use the versioned 4959999 preflight before the scoped foreign key (requiring the default out-of-order mode and a migration account able to see all rows) and compute the canonical length-prefixed SHA-256 `active_name_key` so `uq_fm_active_name` immediately enforces uniqueness. SQLite uses 4960017 after the write guards and adds `uq_fm_active_root_name` to enforce DB-level uniqueness for active ready root entries (including recovered rows). Check with `go test ./modules/filemanagement/database -run TestRegressionFileUpgrade` and `go test -tags=integration ./tests/portability -run TestRealThreeDatabasesFileManagementDirtyUpgrade`.
