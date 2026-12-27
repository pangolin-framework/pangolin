-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_filemanagement_entries (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('file', 'directory')),
  parent_id TEXT NULL REFERENCES pangolin_filemanagement_entries (id) ON DELETE RESTRICT,
  name TEXT NOT NULL,
  normalized_name TEXT NOT NULL,
  active_name_key TEXT NULL,
  storage_key TEXT NOT NULL DEFAULT '',
  content_type TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
  sha256 TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'ready' CHECK (state IN ('pending', 'ready', 'failed')),
  deleted_at TEXT NULL,
  deleted_batch_at TEXT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_fm_active_name
  ON pangolin_filemanagement_entries (tenant_id, scope_kind, scope_id, active_name_key)
  WHERE active_name_key IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_fm_parent
  ON pangolin_filemanagement_entries (tenant_id, scope_kind, scope_id, parent_id, deleted_at);

CREATE TABLE IF NOT EXISTS pangolin_filemanagement_quotas (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  used_bytes INTEGER NOT NULL DEFAULT 0 CHECK (used_bytes >= 0),
  reserved_bytes INTEGER NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id)
);

CREATE TABLE IF NOT EXISTS pangolin_filemanagement_reservations (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  entry_id TEXT NOT NULL,
  reserved_bytes INTEGER NOT NULL CHECK (reserved_bytes >= 0),
  principal_id TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('active', 'consumed', 'released')),
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);

-- +goose Down
SELECT 1;
