-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_jobs_cron_owner_controls (
  schedule_name VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  paused TINYINT(1) NOT NULL DEFAULT 0,
  updated_by VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (schedule_name, tenant_id, scope_kind, scope_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE IF NOT EXISTS pangolin_jobs_cron_manual_triggers (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  schedule_name VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  is_global TINYINT(1) NOT NULL DEFAULT 0,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  requested_by VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  requested_at DATETIME(6) NOT NULL,
  consumed_at DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_cron_manual_triggers_pending (schedule_name, consumed_at, requested_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
