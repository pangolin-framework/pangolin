-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_filemanagement_entries (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  kind VARCHAR(16) COLLATE utf8mb4_bin NOT NULL,
  parent_id VARCHAR(128) COLLATE utf8mb4_bin NULL,
  name VARCHAR(255) NOT NULL,
  normalized_name VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
  active_name_key VARCHAR(400) COLLATE utf8mb4_bin NULL,
  storage_key VARCHAR(512) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  content_type VARCHAR(191) NOT NULL DEFAULT '',
  size_bytes BIGINT NOT NULL DEFAULT 0,
  sha256 VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  state VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'ready',
  deleted_at DATETIME(6) NULL,
  deleted_batch_at DATETIME(6) NULL,
  created_by VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  version BIGINT NOT NULL DEFAULT 1,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_fm_active_name (tenant_id, scope_kind, scope_id, active_name_key(255)),
  KEY idx_fm_parent (tenant_id, scope_kind, scope_id, parent_id, deleted_at),
  CONSTRAINT fk_fm_parent FOREIGN KEY (parent_id) REFERENCES pangolin_filemanagement_entries (id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_filemanagement_quotas (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  used_bytes BIGINT NOT NULL DEFAULT 0,
  reserved_bytes BIGINT NOT NULL DEFAULT 0,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_filemanagement_reservations (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  entry_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  reserved_bytes BIGINT NOT NULL,
  principal_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  state VARCHAR(16) COLLATE utf8mb4_bin NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
