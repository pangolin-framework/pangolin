-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_settings;

CREATE TABLE IF NOT EXISTS pangolin_settings.meta (
  id integer PRIMARY KEY CHECK (id = 1),
  version bigint NOT NULL DEFAULT 0 CHECK (version >= 0)
);
INSERT INTO pangolin_settings.meta (id, version) VALUES (1, 0) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS pangolin_settings.entries (
  tenant_id text NOT NULL DEFAULT '',
  scope_kind text NOT NULL DEFAULT '',
  scope_id text NOT NULL DEFAULT '',
  user_kind text NOT NULL DEFAULT '',
  user_id text NOT NULL DEFAULT '',
  setting_key text NOT NULL,
  value_json text NOT NULL,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, user_kind, user_id, setting_key)
);

CREATE INDEX IF NOT EXISTS idx_settings_entries_key
  ON pangolin_settings.entries (setting_key);

GRANT USAGE ON SCHEMA pangolin_settings TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_settings.meta, pangolin_settings.entries TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
