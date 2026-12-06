-- +goose Up
ALTER TABLE pangolin_deviceauth.registrations
  ADD COLUMN IF NOT EXISTS confirm_code_hash text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0);

CREATE INDEX IF NOT EXISTS idx_deviceauth_nonces_expires
  ON pangolin_deviceauth.request_nonces (expires_at);

ALTER TABLE pangolin_deviceauth.registrations ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_deviceauth.registrations FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS deviceauth_registrations_app ON pangolin_deviceauth.registrations;
CREATE POLICY deviceauth_registrations_app ON pangolin_deviceauth.registrations TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS deviceauth_registrations_worker ON pangolin_deviceauth.registrations;
CREATE POLICY deviceauth_registrations_worker ON pangolin_deviceauth.registrations TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_deviceauth.devices ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_deviceauth.devices FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS deviceauth_devices_app ON pangolin_deviceauth.devices;
CREATE POLICY deviceauth_devices_app ON pangolin_deviceauth.devices TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS deviceauth_devices_worker ON pangolin_deviceauth.devices;
CREATE POLICY deviceauth_devices_worker ON pangolin_deviceauth.devices TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_deviceauth.challenges ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_deviceauth.challenges FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS deviceauth_challenges_app ON pangolin_deviceauth.challenges;
CREATE POLICY deviceauth_challenges_app ON pangolin_deviceauth.challenges TO pangolin_app
  USING (
    COALESCE(current_setting('app.tenant_id', true), '') = ''
    OR EXISTS (
      SELECT 1 FROM pangolin_deviceauth.devices d
      WHERE d.id = device_id AND d.tenant_id = current_setting('app.tenant_id', true)
    )
  )
  WITH CHECK (
    COALESCE(current_setting('app.tenant_id', true), '') = ''
    OR EXISTS (
      SELECT 1 FROM pangolin_deviceauth.devices d
      WHERE d.id = device_id AND d.tenant_id = current_setting('app.tenant_id', true)
    )
  );
DROP POLICY IF EXISTS deviceauth_challenges_worker ON pangolin_deviceauth.challenges;
CREATE POLICY deviceauth_challenges_worker ON pangolin_deviceauth.challenges TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_deviceauth.request_nonces ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_deviceauth.request_nonces FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS deviceauth_nonces_app ON pangolin_deviceauth.request_nonces;
CREATE POLICY deviceauth_nonces_app ON pangolin_deviceauth.request_nonces TO pangolin_app
  USING (
    COALESCE(current_setting('app.tenant_id', true), '') = ''
    OR EXISTS (
      SELECT 1 FROM pangolin_deviceauth.devices d
      WHERE d.id = device_id AND d.tenant_id = current_setting('app.tenant_id', true)
    )
  )
  WITH CHECK (
    COALESCE(current_setting('app.tenant_id', true), '') = ''
    OR EXISTS (
      SELECT 1 FROM pangolin_deviceauth.devices d
      WHERE d.id = device_id AND d.tenant_id = current_setting('app.tenant_id', true)
    )
  );
DROP POLICY IF EXISTS deviceauth_nonces_worker ON pangolin_deviceauth.request_nonces;
CREATE POLICY deviceauth_nonces_worker ON pangolin_deviceauth.request_nonces TO pangolin_worker
  USING (true)
  WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS deviceauth_registrations_deployment ON pangolin_deviceauth.registrations';
  EXECUTE format('CREATE POLICY deviceauth_registrations_deployment ON pangolin_deviceauth.registrations TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS deviceauth_devices_deployment ON pangolin_deviceauth.devices';
  EXECUTE format('CREATE POLICY deviceauth_devices_deployment ON pangolin_deviceauth.devices TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS deviceauth_challenges_deployment ON pangolin_deviceauth.challenges';
  EXECUTE format('CREATE POLICY deviceauth_challenges_deployment ON pangolin_deviceauth.challenges TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS deviceauth_nonces_deployment ON pangolin_deviceauth.request_nonces';
  EXECUTE format('CREATE POLICY deviceauth_nonces_deployment ON pangolin_deviceauth.request_nonces TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS deviceauth_registrations_host ON pangolin_deviceauth.registrations';
    EXECUTE 'CREATE POLICY deviceauth_registrations_host ON pangolin_deviceauth.registrations TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS deviceauth_devices_host ON pangolin_deviceauth.devices';
    EXECUTE 'CREATE POLICY deviceauth_devices_host ON pangolin_deviceauth.devices TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS deviceauth_challenges_host ON pangolin_deviceauth.challenges';
    EXECUTE 'CREATE POLICY deviceauth_challenges_host ON pangolin_deviceauth.challenges TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS deviceauth_nonces_host ON pangolin_deviceauth.request_nonces';
    EXECUTE 'CREATE POLICY deviceauth_nonces_host ON pangolin_deviceauth.request_nonces TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
