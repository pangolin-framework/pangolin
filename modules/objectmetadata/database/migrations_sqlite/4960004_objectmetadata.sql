-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_objectmetadata_entries (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  object_type TEXT NOT NULL,
  object_id TEXT NOT NULL CHECK (trim(object_id) = object_id AND length(object_id) > 0 AND length(object_id) <= 128),
  namespace TEXT NOT NULL,
  meta_key TEXT NOT NULL,
  meta_value TEXT NOT NULL CHECK (length(meta_value) <= 500),
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key)
);

CREATE INDEX IF NOT EXISTS idx_objmeta_lookup
  ON pangolin_objectmetadata_entries (tenant_id, scope_kind, scope_id, object_type, namespace, meta_key, meta_value);

-- +goose Down
SELECT 1;
