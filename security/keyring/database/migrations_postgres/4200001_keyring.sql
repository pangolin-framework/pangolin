-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_security;
CREATE TABLE IF NOT EXISTS pangolin_security.keyring_keys (
  purpose text NOT NULL,
  key_id text NOT NULL,
  algorithm text NOT NULL CHECK (algorithm IN ('AES-256-GCM', 'HS256', 'EdDSA', 'ES256', 'RS256')),
  state text NOT NULL CHECK (state IN ('active', 'retiring', 'revoked')),
  active_purpose text NULL UNIQUE,
  wrapped boolean NOT NULL DEFAULT false,
  material_data text NOT NULL,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NULL,
  PRIMARY KEY (purpose, key_id),
  CONSTRAINT chk_keyring_active_purpose CHECK (
    (state = 'active' AND active_purpose = purpose) OR
    (state <> 'active' AND active_purpose IS NULL)
  )
);
CREATE INDEX IF NOT EXISTS idx_keyring_keys_purpose_created
  ON pangolin_security.keyring_keys (purpose, created_at DESC);
GRANT USAGE ON SCHEMA pangolin_security TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE ON pangolin_security.keyring_keys TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
