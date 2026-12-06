-- +goose Up
CREATE INDEX IF NOT EXISTS idx_api_keys_expiring_active
  ON pangolin_security.api_keys (tenant_id, scope_kind, scope_id, revoked_at, expiry_notified_at, expires_at);

ALTER TABLE pangolin_security.api_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.api_keys FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS api_keys_app ON pangolin_security.api_keys;
CREATE POLICY api_keys_app ON pangolin_security.api_keys TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS api_keys_worker ON pangolin_security.api_keys;
CREATE POLICY api_keys_worker ON pangolin_security.api_keys TO pangolin_worker
  USING (true)
  WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS api_keys_deployment ON pangolin_security.api_keys';
  EXECUTE format('CREATE POLICY api_keys_deployment ON pangolin_security.api_keys TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS api_keys_host ON pangolin_security.api_keys';
    EXECUTE 'CREATE POLICY api_keys_host ON pangolin_security.api_keys TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
