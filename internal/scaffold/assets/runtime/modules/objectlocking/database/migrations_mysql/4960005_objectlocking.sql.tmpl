-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_objectlocking_locks (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  object_type VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  object_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  token_hash VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  holder_principal_kind VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  holder_principal_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  acquired_at DATETIME(6) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  reason VARCHAR(500) NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id),
  KEY idx_objlock_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
