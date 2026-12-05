-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_definitions;

CREATE TABLE IF NOT EXISTS pangolin_definitions.entries (
  service_namespace text NOT NULL,
  kind text NOT NULL,
  name text NOT NULL,
  content_hash text NOT NULL,
  payload_json text NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (service_namespace, kind, name)
);

CREATE INDEX IF NOT EXISTS idx_definitions_kind
  ON pangolin_definitions.entries (kind, name);

GRANT USAGE ON SCHEMA pangolin_definitions TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_definitions.entries TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
