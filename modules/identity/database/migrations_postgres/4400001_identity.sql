-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_identity;

CREATE TABLE IF NOT EXISTS pangolin_identity.accounts (
  id text NOT NULL,
  tenant_id text NOT NULL,
  unique_scope text NOT NULL,
  username text NOT NULL,
  username_norm text NOT NULL,
  email text NOT NULL,
  email_norm text NOT NULL,
  display_name text NOT NULL DEFAULT '',
  state text NOT NULL CHECK (state IN ('active', 'pending', 'suspended', 'rejected')),
  password_hash text NOT NULL DEFAULT '',
  revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
  totp_enabled boolean NOT NULL DEFAULT false,
  totp_secret_enc text NOT NULL DEFAULT '',
  last_totp_step bigint NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (unique_scope, username_norm),
  UNIQUE (unique_scope, email_norm)
);

CREATE INDEX IF NOT EXISTS idx_identity_accounts_tenant_state
  ON pangolin_identity.accounts (tenant_id, state, created_at DESC);

CREATE TABLE IF NOT EXISTS pangolin_identity.totp_recovery_codes (
  tenant_id text NOT NULL,
  account_id text NOT NULL,
  code_hash text NOT NULL,
  used_at timestamptz NULL,
  PRIMARY KEY (tenant_id, account_id, code_hash),
  FOREIGN KEY (tenant_id, account_id) REFERENCES pangolin_identity.accounts (tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pangolin_identity.sessions (
  id text NOT NULL,
  tenant_id text NOT NULL,
  account_id text NOT NULL,
  token_hash text NOT NULL UNIQUE,
  client_ip text NOT NULL DEFAULT '',
  user_agent text NOT NULL DEFAULT '',
  revoked boolean NOT NULL DEFAULT false,
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  last_seen_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id),
  FOREIGN KEY (tenant_id, account_id) REFERENCES pangolin_identity.accounts (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_identity_sessions_account
  ON pangolin_identity.sessions (tenant_id, account_id, revoked);

CREATE TABLE IF NOT EXISTS pangolin_identity.refresh_tokens (
  id text PRIMARY KEY,
  family_id text NOT NULL,
  tenant_id text NOT NULL,
  account_id text NOT NULL,
  session_id text NOT NULL,
  token_hash text NOT NULL UNIQUE,
  used_at timestamptz NULL,
  revoked boolean NOT NULL DEFAULT false,
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  FOREIGN KEY (tenant_id, session_id) REFERENCES pangolin_identity.sessions (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_identity_refresh_family
  ON pangolin_identity.refresh_tokens (family_id);

CREATE INDEX IF NOT EXISTS idx_identity_refresh_account
  ON pangolin_identity.refresh_tokens (tenant_id, account_id);

CREATE TABLE IF NOT EXISTS pangolin_identity.security_events (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  account_id text NOT NULL DEFAULT '',
  kind text NOT NULL,
  client_ip text NOT NULL DEFAULT '',
  details text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_identity_security_events_tenant
  ON pangolin_identity.security_events (tenant_id, created_at DESC);

GRANT USAGE ON SCHEMA pangolin_identity TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_identity.accounts,
  pangolin_identity.totp_recovery_codes,
  pangolin_identity.sessions,
  pangolin_identity.refresh_tokens,
  pangolin_identity.security_events
TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
