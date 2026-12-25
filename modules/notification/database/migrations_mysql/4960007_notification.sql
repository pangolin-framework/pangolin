-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_notification_messages (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  recipient_kind VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  recipient_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  category VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  severity VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'info',
  title VARCHAR(255) NOT NULL,
  summary TEXT NOT NULL,
  action_url VARCHAR(512) NOT NULL DEFAULT '',
  read_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id),
  KEY idx_notif_inbox (tenant_id, scope_kind, scope_id, recipient_kind, recipient_id, read_at, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_notification_preferences (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  principal_kind VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  principal_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  category VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  channel VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  enabled TINYINT(1) NOT NULL DEFAULT 1,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, category, channel)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
