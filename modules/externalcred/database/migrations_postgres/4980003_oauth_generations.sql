-- +goose Up
-- No FK to connections or accounts. A tombstone must outlive deletion.
CREATE TABLE IF NOT EXISTS pangolin_externalcred.oauth_generations (
  tenant_id TEXT NOT NULL,
  subject_kind VARCHAR(32) NOT NULL,
  subject_id TEXT NOT NULL,
  generation BIGINT NOT NULL CHECK (generation >= 0),
  PRIMARY KEY (tenant_id, subject_kind, subject_id)
);

GRANT SELECT, INSERT, UPDATE ON pangolin_externalcred.oauth_generations TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_externalcred.oauth_generations ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_externalcred.oauth_generations FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS extcred_oauth_generations_tenant ON pangolin_externalcred.oauth_generations;
CREATE POLICY extcred_oauth_generations_tenant ON pangolin_externalcred.oauth_generations TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS extcred_oauth_generations_deployment ON pangolin_externalcred.oauth_generations';
  EXECUTE format('CREATE POLICY extcred_oauth_generations_deployment ON pangolin_externalcred.oauth_generations TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS extcred_oauth_generations_host ON pangolin_externalcred.oauth_generations';
    EXECUTE 'CREATE POLICY extcred_oauth_generations_host ON pangolin_externalcred.oauth_generations TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
