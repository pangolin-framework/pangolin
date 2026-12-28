-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_identity_webauthn_credentials (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  credential_id TEXT NOT NULL,
  public_key_cose BLOB NOT NULL,
  algorithm INTEGER NOT NULL,
  aaguid TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  sign_count INTEGER NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
  backup_eligible INTEGER NOT NULL DEFAULT 0,
  backup_state INTEGER NOT NULL DEFAULT 0,
  frozen INTEGER NOT NULL DEFAULT 0,
  frozen_reason TEXT NOT NULL DEFAULT '',
  transports_json TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL,
  last_used_at TEXT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, credential_id)
);

CREATE INDEX IF NOT EXISTS idx_identity_webauthn_account
  ON pangolin_identity_webauthn_credentials (tenant_id, account_id);
-- +goose Down
SELECT 1;
