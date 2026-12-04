-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_identity;

CREATE TABLE IF NOT EXISTS pangolin_identity.oidc_providers (
  tenant_id text NOT NULL,
  provider_id text NOT NULL,
  name text NOT NULL,
  issuer_url text NOT NULL,
  client_id text NOT NULL,
  client_secret_enc text NOT NULL,
  redirect_url text NOT NULL,
  scopes_json text NOT NULL DEFAULT '["openid","email","profile"]',
  group_claim text NOT NULL DEFAULT 'groups',
  group_role_map_json text NOT NULL DEFAULT '{}',
  enabled boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, provider_id)
);

CREATE TABLE IF NOT EXISTS pangolin_identity.oidc_links (
  tenant_id text NOT NULL,
  provider_id text NOT NULL,
  external_subject text NOT NULL,
  account_id text NOT NULL,
  email text NOT NULL DEFAULT '',
  linked_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, provider_id, external_subject),
  FOREIGN KEY (tenant_id, provider_id) REFERENCES pangolin_identity.oidc_providers (tenant_id, provider_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_identity_oidc_links_account
  ON pangolin_identity.oidc_links (tenant_id, account_id);

GRANT USAGE ON SCHEMA pangolin_identity TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_identity.oidc_providers,
  pangolin_identity.oidc_links
TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
