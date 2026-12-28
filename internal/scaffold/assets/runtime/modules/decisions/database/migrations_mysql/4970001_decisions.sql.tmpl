-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_decisions_decision_logs (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  decision_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  parent_decision_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  decision_name VARCHAR(150) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  provider VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  model_version VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  resolution_source VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  determined TINYINT(1) NOT NULL,
  confidence DOUBLE NULL,
  undetermined_code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  undetermined_message TEXT NOT NULL,
  input_redacted MEDIUMTEXT NULL,
  output_redacted MEDIUMTEXT NULL,
  duration_ms BIGINT NOT NULL DEFAULT 0,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, decision_id),
  KEY idx_decisions_logs_lookup (tenant_id, scope_kind, scope_id, decision_name, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
