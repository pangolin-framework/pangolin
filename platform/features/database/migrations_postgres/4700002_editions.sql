-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_features;

CREATE TABLE IF NOT EXISTS pangolin_features.editions (
  id text PRIMARY KEY,
  code text NOT NULL UNIQUE,
  display_name text NOT NULL,
  description text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_features.edition_features (
  edition_id text NOT NULL REFERENCES pangolin_features.editions(id) ON DELETE CASCADE,
  feature_name text NOT NULL,
  feature_value text NOT NULL,
  PRIMARY KEY (edition_id, feature_name)
);

CREATE TABLE IF NOT EXISTS pangolin_features.tenant_editions (
  tenant_id text PRIMARY KEY,
  edition_id text NOT NULL REFERENCES pangolin_features.editions(id),
  assigned_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_features.tenant_overrides (
  tenant_id text NOT NULL,
  feature_name text NOT NULL,
  feature_value text NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, feature_name)
);

GRANT USAGE ON SCHEMA pangolin_features TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_features.editions,
  pangolin_features.edition_features,
  pangolin_features.tenant_editions,
  pangolin_features.tenant_overrides
TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
