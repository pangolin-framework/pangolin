-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_tenantmanagement;
GRANT USAGE ON SCHEMA pangolin_tenantmanagement TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_tenantmanagement.tenants (
  id text PRIMARY KEY,
  name varchar(128) NOT NULL,
  normalized_name varchar(128) NOT NULL UNIQUE,
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended', 'deleted')),
  dsn_ciphertext text NOT NULL DEFAULT '',
  dsn_version bigint NOT NULL DEFAULT 0,
  extra_properties text NOT NULL DEFAULT '{}',
  version bigint NOT NULL DEFAULT 1,
  deleted_at timestamptz NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);

GRANT SELECT, INSERT, UPDATE ON pangolin_tenantmanagement.tenants TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_tenantmanagement.tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_tenantmanagement.tenants FORCE ROW LEVEL SECURITY;
CREATE POLICY tm_tenants_host ON pangolin_tenantmanagement.tenants TO pangolin_app
  USING (COALESCE(current_setting('app.scope_kind', true), '') IN ('', 'host'))
  WITH CHECK (COALESCE(current_setting('app.scope_kind', true), '') IN ('', 'host'));
CREATE POLICY tm_tenants_worker ON pangolin_tenantmanagement.tenants TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
