-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_security.role_templates (
  tenant_id text NOT NULL DEFAULT '',
  target_scope_kind text NOT NULL CHECK (length(trim(target_scope_kind)) > 0 AND target_scope_kind <> '*'),
  role_id text NOT NULL CHECK (length(trim(role_id)) > 0),
  name text NOT NULL,
  name_norm text NOT NULL,
  description text NOT NULL DEFAULT '',
  is_static boolean NOT NULL DEFAULT false,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, target_scope_kind, role_id),
  UNIQUE (tenant_id, target_scope_kind, name_norm)
);

CREATE TABLE IF NOT EXISTS pangolin_security.role_template_grants (
  tenant_id text NOT NULL DEFAULT '',
  target_scope_kind text NOT NULL,
  role_id text NOT NULL,
  permission text NOT NULL CHECK (length(trim(permission)) > 0),
  decision text NOT NULL CHECK (decision IN ('allow', 'deny')),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, target_scope_kind, role_id, permission),
  FOREIGN KEY (tenant_id, target_scope_kind, role_id)
    REFERENCES pangolin_security.role_templates (tenant_id, target_scope_kind, role_id)
    ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_role_template_grants_lookup
  ON pangolin_security.role_template_grants (tenant_id, target_scope_kind, permission);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_security.role_templates, pangolin_security.role_template_grants
  TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_security.role_templates ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.role_templates FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS role_templates_tenant ON pangolin_security.role_templates;
CREATE POLICY role_templates_tenant ON pangolin_security.role_templates TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));
DROP POLICY IF EXISTS role_templates_system_read ON pangolin_security.role_templates;
CREATE POLICY role_templates_system_read ON pangolin_security.role_templates FOR SELECT TO pangolin_app, pangolin_worker
  USING (tenant_id = '');

ALTER TABLE pangolin_security.role_template_grants ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.role_template_grants FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS role_template_grants_tenant ON pangolin_security.role_template_grants;
CREATE POLICY role_template_grants_tenant ON pangolin_security.role_template_grants TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));
DROP POLICY IF EXISTS role_template_grants_system_read ON pangolin_security.role_template_grants;
CREATE POLICY role_template_grants_system_read ON pangolin_security.role_template_grants FOR SELECT TO pangolin_app, pangolin_worker
  USING (tenant_id = '');

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS role_templates_deployment ON pangolin_security.role_templates';
  EXECUTE format('CREATE POLICY role_templates_deployment ON pangolin_security.role_templates TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS role_template_grants_deployment ON pangolin_security.role_template_grants';
  EXECUTE format('CREATE POLICY role_template_grants_deployment ON pangolin_security.role_template_grants TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS role_templates_host ON pangolin_security.role_templates';
    EXECUTE 'CREATE POLICY role_templates_host ON pangolin_security.role_templates TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS role_template_grants_host ON pangolin_security.role_template_grants';
    EXECUTE 'CREATE POLICY role_template_grants_host ON pangolin_security.role_template_grants TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
