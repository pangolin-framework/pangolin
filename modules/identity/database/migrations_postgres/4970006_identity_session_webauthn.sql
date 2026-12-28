-- +goose Up
CREATE TABLE pangolin_identity.session_authentications (
  tenant_id text NOT NULL,
  session_id text NOT NULL,
  method text NOT NULL,
  verified_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, session_id, method),
  FOREIGN KEY (tenant_id, session_id) REFERENCES pangolin_identity.sessions (tenant_id, id) ON DELETE CASCADE
);

GRANT SELECT, INSERT ON pangolin_identity.session_authentications TO pangolin_app, pangolin_worker;
ALTER TABLE pangolin_identity.session_authentications ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.session_authentications FORCE ROW LEVEL SECURITY;
CREATE POLICY identity_session_authentications_app ON pangolin_identity.session_authentications TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY identity_session_authentications_worker ON pangolin_identity.session_authentications TO pangolin_worker
  USING (true)
  WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE format('CREATE POLICY identity_session_authentications_deployment ON pangolin_identity.session_authentications TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'CREATE POLICY identity_session_authentications_host ON pangolin_identity.session_authentications TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
