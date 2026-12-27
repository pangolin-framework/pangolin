-- +goose Up
ALTER TABLE pangolin_workflow_instances
  ADD COLUMN definition_version BIGINT NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS pangolin_workflow_definitions (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  workflow_name VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  version BIGINT NOT NULL,
  spec_json MEDIUMTEXT NOT NULL,
  published_by VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  published_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, workflow_name, version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
