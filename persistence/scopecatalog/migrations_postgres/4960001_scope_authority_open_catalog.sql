-- +goose Up
-- Allow the least-privilege metadata authority role (when provisioned) to read
-- custom scope kinds from the neutral resource_scopes catalog in addition to
-- org.enterprise and org.organization. Confers no business table access.
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_scope_authority') THEN
    EXECUTE 'GRANT USAGE ON SCHEMA pangolin TO pangolin_scope_authority';
    EXECUTE 'GRANT SELECT ON pangolin.resource_scopes TO pangolin_scope_authority';
    EXECUTE 'DROP POLICY IF EXISTS pangolin_open_catalog_read ON pangolin.resource_scopes';
    EXECUTE 'CREATE POLICY pangolin_open_catalog_read ON pangolin.resource_scopes FOR SELECT TO pangolin_scope_authority USING (true)';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_scope_authority') THEN
    EXECUTE 'DROP POLICY IF EXISTS pangolin_open_catalog_read ON pangolin.resource_scopes';
  END IF;
END $$;
-- +goose StatementEnd
