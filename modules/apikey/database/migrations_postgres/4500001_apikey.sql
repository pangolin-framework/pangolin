-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_security;

CREATE TABLE IF NOT EXISTS pangolin_security.api_keys (
  id text NOT NULL,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  name text NOT NULL,
  prefix text NOT NULL,
  secret_hash text NOT NULL UNIQUE,
  prev_secret_hash text NULL UNIQUE,
  prev_expires_at timestamptz NULL,
  creator_kind text NOT NULL,
  creator_id text NOT NULL,
  permissions_json text NOT NULL,
  expires_at timestamptz NULL,
  expiry_notified_at timestamptz NULL,
  revoked_at timestamptz NULL,
  last_used_at timestamptz NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
);

CREATE INDEX IF NOT EXISTS idx_api_keys_expiring
  ON pangolin_security.api_keys (tenant_id, scope_kind, scope_id, expires_at);

GRANT USAGE ON SCHEMA pangolin_security TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_security.api_keys TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
