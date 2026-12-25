-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_tenantmanagement_tenants (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  name VARCHAR(128) NOT NULL,
  normalized_name VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  state VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'active',
  dsn_ciphertext MEDIUMTEXT NOT NULL,
  dsn_version BIGINT NOT NULL DEFAULT 0,
  extra_properties TEXT NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  deleted_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uq_tm_tenants_norm_name (normalized_name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
