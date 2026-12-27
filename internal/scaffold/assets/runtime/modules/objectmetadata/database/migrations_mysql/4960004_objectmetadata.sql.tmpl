-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_objectmetadata_entries (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  object_type VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  object_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  -- ValidDottedName requires ASCII. This keeps both full index definitions
  -- at 2944 bytes, below the 3072-byte InnoDB limit, without truncating keys.
  namespace VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  meta_key VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  meta_value VARCHAR(500) COLLATE utf8mb4_bin NOT NULL,
  updated_by VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key),
  KEY idx_objmeta_lookup (tenant_id, scope_kind, scope_id, object_type, namespace, meta_key, meta_value(128))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
