-- +goose Up
ALTER TABLE pangolin_identity.oidc_links
  ADD COLUMN IF NOT EXISTS synced_roles_json text NOT NULL DEFAULT '[]';

ALTER TABLE pangolin_identity.oidc_providers ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.oidc_providers FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_oidc_providers_app ON pangolin_identity.oidc_providers;
CREATE POLICY identity_oidc_providers_app ON pangolin_identity.oidc_providers TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_oidc_providers_worker ON pangolin_identity.oidc_providers;
CREATE POLICY identity_oidc_providers_worker ON pangolin_identity.oidc_providers TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_identity.oidc_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_identity.oidc_links FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS identity_oidc_links_app ON pangolin_identity.oidc_links;
CREATE POLICY identity_oidc_links_app ON pangolin_identity.oidc_links TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS identity_oidc_links_worker ON pangolin_identity.oidc_links;
CREATE POLICY identity_oidc_links_worker ON pangolin_identity.oidc_links TO pangolin_worker
  USING (true)
  WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS identity_oidc_providers_deployment ON pangolin_identity.oidc_providers';
  EXECUTE format('CREATE POLICY identity_oidc_providers_deployment ON pangolin_identity.oidc_providers TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS identity_oidc_links_deployment ON pangolin_identity.oidc_links';
  EXECUTE format('CREATE POLICY identity_oidc_links_deployment ON pangolin_identity.oidc_links TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS identity_oidc_providers_host ON pangolin_identity.oidc_providers';
    EXECUTE 'CREATE POLICY identity_oidc_providers_host ON pangolin_identity.oidc_providers TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS identity_oidc_links_host ON pangolin_identity.oidc_links';
    EXECUTE 'CREATE POLICY identity_oidc_links_host ON pangolin_identity.oidc_links TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
