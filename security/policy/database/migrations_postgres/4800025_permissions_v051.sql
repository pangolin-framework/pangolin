-- +goose Up
ALTER TABLE pangolin_security.roles ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.roles FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS roles_tenant ON pangolin_security.roles;
CREATE POLICY roles_tenant ON pangolin_security.roles TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

ALTER TABLE pangolin_security.role_assignments ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.role_assignments FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS role_assignments_tenant ON pangolin_security.role_assignments;
CREATE POLICY role_assignments_tenant ON pangolin_security.role_assignments TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

ALTER TABLE pangolin_security.permission_grants ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.permission_grants FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS permission_grants_tenant ON pangolin_security.permission_grants;
CREATE POLICY permission_grants_tenant ON pangolin_security.permission_grants TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));
DROP POLICY IF EXISTS permission_grants_system_read ON pangolin_security.permission_grants;
CREATE POLICY permission_grants_system_read ON pangolin_security.permission_grants FOR SELECT TO pangolin_app, pangolin_worker
  USING (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND provider = 'system');

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS roles_deployment ON pangolin_security.roles';
  EXECUTE format('CREATE POLICY roles_deployment ON pangolin_security.roles TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS role_assignments_deployment ON pangolin_security.role_assignments';
  EXECUTE format('CREATE POLICY role_assignments_deployment ON pangolin_security.role_assignments TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS permission_grants_deployment ON pangolin_security.permission_grants';
  EXECUTE format('CREATE POLICY permission_grants_deployment ON pangolin_security.permission_grants TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS roles_host ON pangolin_security.roles';
    EXECUTE 'CREATE POLICY roles_host ON pangolin_security.roles TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS role_assignments_host ON pangolin_security.role_assignments';
    EXECUTE 'CREATE POLICY role_assignments_host ON pangolin_security.role_assignments TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS permission_grants_host ON pangolin_security.permission_grants';
    EXECUTE 'CREATE POLICY permission_grants_host ON pangolin_security.permission_grants TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
