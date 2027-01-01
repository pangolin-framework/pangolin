-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_externalcred;

CREATE TABLE IF NOT EXISTS pangolin_externalcred.connections (
  tenant_id text NOT NULL,
  connection_id text NOT NULL,
  name text NOT NULL,
  auth_type text NOT NULL CHECK (auth_type IN ('oauth2_pkce', 'machine_token')),
  authorize_url text NOT NULL DEFAULT '',
  token_url text NOT NULL DEFAULT '',
  api_base_url text NOT NULL,
  client_id text NOT NULL DEFAULT '',
  client_secret_enc text NOT NULL DEFAULT '',
  redirect_url text NOT NULL DEFAULT '',
  default_scopes text NOT NULL DEFAULT '',
  allow_private_net boolean NOT NULL DEFAULT false,
  ca_pem text NOT NULL DEFAULT '',
  enabled boolean NOT NULL DEFAULT true,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, connection_id)
);

CREATE TABLE IF NOT EXISTS pangolin_externalcred.principal_tokens (
  tenant_id text NOT NULL,
  connection_id text NOT NULL,
  principal_kind text NOT NULL CHECK (principal_kind IN ('user', 'service')),
  principal_id text NOT NULL,
  external_account_id text NOT NULL DEFAULT '',
  access_token_enc text NOT NULL,
  refresh_token_enc text NOT NULL DEFAULT '',
  token_type text NOT NULL DEFAULT 'Bearer',
  scopes text NOT NULL DEFAULT '',
  expires_at timestamptz NULL,
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'revoked', 'expired')),
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, connection_id, principal_kind, principal_id),
  FOREIGN KEY (tenant_id, connection_id)
    REFERENCES pangolin_externalcred.connections (tenant_id, connection_id)
    ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_externalcred_tokens_principal
  ON pangolin_externalcred.principal_tokens (tenant_id, principal_kind, principal_id, state);

GRANT USAGE ON SCHEMA pangolin_externalcred TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_externalcred.connections, pangolin_externalcred.principal_tokens
  TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_externalcred.connections ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_externalcred.connections FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS extcred_connections_tenant ON pangolin_externalcred.connections;
CREATE POLICY extcred_connections_tenant ON pangolin_externalcred.connections TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

ALTER TABLE pangolin_externalcred.principal_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_externalcred.principal_tokens FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS extcred_tokens_tenant ON pangolin_externalcred.principal_tokens;
CREATE POLICY extcred_tokens_tenant ON pangolin_externalcred.principal_tokens TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS extcred_connections_deployment ON pangolin_externalcred.connections';
  EXECUTE format('CREATE POLICY extcred_connections_deployment ON pangolin_externalcred.connections TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS extcred_tokens_deployment ON pangolin_externalcred.principal_tokens';
  EXECUTE format('CREATE POLICY extcred_tokens_deployment ON pangolin_externalcred.principal_tokens TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS extcred_connections_host ON pangolin_externalcred.connections';
    EXECUTE 'CREATE POLICY extcred_connections_host ON pangolin_externalcred.connections TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS extcred_tokens_host ON pangolin_externalcred.principal_tokens';
    EXECUTE 'CREATE POLICY extcred_tokens_host ON pangolin_externalcred.principal_tokens TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
