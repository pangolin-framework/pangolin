-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_notification_messages (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  recipient_kind TEXT NOT NULL,
  recipient_id TEXT NOT NULL,
  category TEXT NOT NULL,
  severity TEXT NOT NULL DEFAULT 'info',
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  action_url TEXT NOT NULL DEFAULT '',
  read_at TEXT NULL,
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_notif_inbox
  ON pangolin_notification_messages (tenant_id, scope_kind, scope_id, recipient_kind, recipient_id, read_at, created_at);

CREATE TABLE IF NOT EXISTS pangolin_notification_preferences (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  principal_kind TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  category TEXT NOT NULL,
  channel TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, category, channel)
);

-- +goose Down
SELECT 1;
