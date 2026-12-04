-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_i18n;

CREATE TABLE IF NOT EXISTS pangolin_i18n.meta (
  id integer PRIMARY KEY CHECK (id = 1),
  version bigint NOT NULL DEFAULT 0 CHECK (version >= 0)
);
INSERT INTO pangolin_i18n.meta (id, version) VALUES (1, 0) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS pangolin_i18n.overrides (
  tenant_id text NOT NULL DEFAULT '',
  resource text NOT NULL,
  locale text NOT NULL,
  text_key text NOT NULL,
  text_value text NOT NULL,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, resource, locale, text_key)
);

CREATE TABLE IF NOT EXISTS pangolin_i18n.tenant_timezones (
  tenant_id text PRIMARY KEY,
  timezone text NOT NULL,
  updated_at timestamptz NOT NULL
);

GRANT USAGE ON SCHEMA pangolin_i18n TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_i18n.meta, pangolin_i18n.overrides, pangolin_i18n.tenant_timezones TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
