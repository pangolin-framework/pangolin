-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_identity;
GRANT USAGE ON SCHEMA pangolin_identity TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_identity.webauthn_credentials (
  tenant_id text NOT NULL,
  id varchar(128) NOT NULL,
  account_id varchar(128) NOT NULL,
  credential_id varchar(1400) NOT NULL,
  public_key_cose bytea NOT NULL,
  algorithm integer NOT NULL,
  aaguid varchar(64) NOT NULL DEFAULT '',
  name varchar(128) NOT NULL DEFAULT '',
  sign_count bigint NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
  backup_eligible boolean NOT NULL DEFAULT false,
  backup_state boolean NOT NULL DEFAULT false,
  frozen boolean NOT NULL DEFAULT false,
  frozen_reason varchar(128) NOT NULL DEFAULT '',
  transports_json text NOT NULL DEFAULT '[]',
  created_at timestamptz NOT NULL,
  last_used_at timestamptz NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, credential_id)
);

CREATE INDEX IF NOT EXISTS idx_identity_webauthn_account
  ON pangolin_identity.webauthn_credentials (tenant_id, account_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_identity.webauthn_credentials TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_identity.webauthn_credentials ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.webauthn_credentials FORCE ROW LEVEL SECURITY;
CREATE POLICY identity_webauthn_app ON pangolin_identity.webauthn_credentials TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY identity_webauthn_worker ON pangolin_identity.webauthn_credentials TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
