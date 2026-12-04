-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_tenantdb;

CREATE TABLE IF NOT EXISTS pangolin_tenantdb.databases (
  tenant_id text PRIMARY KEY,
  driver text NOT NULL,
  encrypted_dsn text NOT NULL,
  state text NOT NULL DEFAULT 'active',
  updated_at timestamptz NOT NULL
);

GRANT USAGE ON SCHEMA pangolin_tenantdb TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_tenantdb.databases TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
