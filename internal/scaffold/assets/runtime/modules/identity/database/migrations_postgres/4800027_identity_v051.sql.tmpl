-- +goose Up
ALTER TABLE pangolin_identity.accounts
  ADD COLUMN IF NOT EXISTS pending_totp_secret_enc text NOT NULL DEFAULT '';

ALTER TABLE pangolin_identity.sessions
  ADD COLUMN IF NOT EXISTS account_revision bigint NOT NULL DEFAULT 1 CHECK (account_revision >= 1),
  ADD COLUMN IF NOT EXISTS mfa_verified boolean NOT NULL DEFAULT false;

ALTER TABLE pangolin_identity.refresh_tokens
  ADD COLUMN IF NOT EXISTS account_revision bigint NOT NULL DEFAULT 1 CHECK (account_revision >= 1);

CREATE INDEX IF NOT EXISTS idx_identity_refresh_session
  ON pangolin_identity.refresh_tokens (tenant_id, session_id);

UPDATE pangolin_identity.sessions s
SET account_revision = a.revision
FROM pangolin_identity.accounts a
WHERE a.tenant_id = s.tenant_id AND a.id = s.account_id;

UPDATE pangolin_identity.refresh_tokens r
SET account_revision = a.revision
FROM pangolin_identity.accounts a
WHERE a.tenant_id = r.tenant_id AND a.id = r.account_id;

ALTER TABLE pangolin_identity.accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.accounts FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_accounts_app ON pangolin_identity.accounts;
CREATE POLICY identity_accounts_app ON pangolin_identity.accounts TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_accounts_worker ON pangolin_identity.accounts;
CREATE POLICY identity_accounts_worker ON pangolin_identity.accounts TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_identity.totp_recovery_codes ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.totp_recovery_codes FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_totp_recovery_app ON pangolin_identity.totp_recovery_codes;
CREATE POLICY identity_totp_recovery_app ON pangolin_identity.totp_recovery_codes TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_totp_recovery_worker ON pangolin_identity.totp_recovery_codes;
CREATE POLICY identity_totp_recovery_worker ON pangolin_identity.totp_recovery_codes TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_identity.sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.sessions FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_sessions_app ON pangolin_identity.sessions;
CREATE POLICY identity_sessions_app ON pangolin_identity.sessions TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_sessions_worker ON pangolin_identity.sessions;
CREATE POLICY identity_sessions_worker ON pangolin_identity.sessions TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_identity.refresh_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.refresh_tokens FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_refresh_tokens_app ON pangolin_identity.refresh_tokens;
CREATE POLICY identity_refresh_tokens_app ON pangolin_identity.refresh_tokens TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_refresh_tokens_worker ON pangolin_identity.refresh_tokens;
CREATE POLICY identity_refresh_tokens_worker ON pangolin_identity.refresh_tokens TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_identity.security_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.security_events FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_security_events_app ON pangolin_identity.security_events;
CREATE POLICY identity_security_events_app ON pangolin_identity.security_events TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_security_events_worker ON pangolin_identity.security_events;
CREATE POLICY identity_security_events_worker ON pangolin_identity.security_events TO pangolin_worker
  USING (true)
  WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS identity_accounts_deployment ON pangolin_identity.accounts';
  EXECUTE format('CREATE POLICY identity_accounts_deployment ON pangolin_identity.accounts TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS identity_totp_recovery_deployment ON pangolin_identity.totp_recovery_codes';
  EXECUTE format('CREATE POLICY identity_totp_recovery_deployment ON pangolin_identity.totp_recovery_codes TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS identity_sessions_deployment ON pangolin_identity.sessions';
  EXECUTE format('CREATE POLICY identity_sessions_deployment ON pangolin_identity.sessions TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS identity_refresh_tokens_deployment ON pangolin_identity.refresh_tokens';
  EXECUTE format('CREATE POLICY identity_refresh_tokens_deployment ON pangolin_identity.refresh_tokens TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS identity_security_events_deployment ON pangolin_identity.security_events';
  EXECUTE format('CREATE POLICY identity_security_events_deployment ON pangolin_identity.security_events TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS identity_accounts_host ON pangolin_identity.accounts';
    EXECUTE 'CREATE POLICY identity_accounts_host ON pangolin_identity.accounts TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS identity_totp_recovery_host ON pangolin_identity.totp_recovery_codes';
    EXECUTE 'CREATE POLICY identity_totp_recovery_host ON pangolin_identity.totp_recovery_codes TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS identity_sessions_host ON pangolin_identity.sessions';
    EXECUTE 'CREATE POLICY identity_sessions_host ON pangolin_identity.sessions TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS identity_refresh_tokens_host ON pangolin_identity.refresh_tokens';
    EXECUTE 'CREATE POLICY identity_refresh_tokens_host ON pangolin_identity.refresh_tokens TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS identity_security_events_host ON pangolin_identity.security_events';
    EXECUTE 'CREATE POLICY identity_security_events_host ON pangolin_identity.security_events TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
