-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_notification;
GRANT USAGE ON SCHEMA pangolin_notification TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_notification.messages (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  recipient_kind text NOT NULL,
  recipient_id text NOT NULL,
  category text NOT NULL,
  severity text NOT NULL DEFAULT 'info',
  title text NOT NULL,
  summary text NOT NULL DEFAULT '',
  action_url text NOT NULL DEFAULT '',
  read_at timestamptz NULL,
  created_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_notif_inbox
  ON pangolin_notification.messages (tenant_id, scope_kind, scope_id, recipient_kind, recipient_id, read_at, created_at);

CREATE TABLE IF NOT EXISTS pangolin_notification.preferences (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  principal_kind text NOT NULL,
  principal_id text NOT NULL,
  category text NOT NULL,
  channel text NOT NULL,
  enabled boolean NOT NULL DEFAULT true,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, category, channel)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_notification.messages, pangolin_notification.preferences TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_notification.messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_notification.messages FORCE ROW LEVEL SECURITY;
CREATE POLICY notif_messages_app ON pangolin_notification.messages TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY notif_messages_worker ON pangolin_notification.messages TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_notification.preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_notification.preferences FORCE ROW LEVEL SECURITY;
CREATE POLICY notif_prefs_app ON pangolin_notification.preferences TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY notif_prefs_worker ON pangolin_notification.preferences TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
