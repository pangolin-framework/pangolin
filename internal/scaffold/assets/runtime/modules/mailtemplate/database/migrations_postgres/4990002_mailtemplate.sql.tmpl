-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_mailtemplate;

CREATE TABLE IF NOT EXISTS pangolin_mailtemplate.overrides (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('template', 'layout')),
  name text NOT NULL,
  locale text NOT NULL,
  subject text NOT NULL DEFAULT '',
  html_body text NOT NULL DEFAULT '',
  text_body text NOT NULL DEFAULT '',
  updated_by text NOT NULL DEFAULT '',
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, kind, name, locale)
);

CREATE INDEX IF NOT EXISTS idx_mailtemplate_overrides_lookup
  ON pangolin_mailtemplate.overrides (tenant_id, scope_kind, scope_id, kind, name);

GRANT USAGE ON SCHEMA pangolin_mailtemplate TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_mailtemplate.overrides TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_mailtemplate.overrides ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_mailtemplate.overrides FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS mailtemplate_overrides_app ON pangolin_mailtemplate.overrides;
CREATE POLICY mailtemplate_overrides_app ON pangolin_mailtemplate.overrides TO pangolin_app
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), '') AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '') AND scope_id = COALESCE(current_setting('app.scope_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), '') AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '') AND scope_id = COALESCE(current_setting('app.scope_id', true), ''));

DROP POLICY IF EXISTS mailtemplate_overrides_worker ON pangolin_mailtemplate.overrides;
CREATE POLICY mailtemplate_overrides_worker ON pangolin_mailtemplate.overrides TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS mailtemplate_overrides_deployment ON pangolin_mailtemplate.overrides';
  EXECUTE format('CREATE POLICY mailtemplate_overrides_deployment ON pangolin_mailtemplate.overrides TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS mailtemplate_overrides_host ON pangolin_mailtemplate.overrides';
    EXECUTE 'CREATE POLICY mailtemplate_overrides_host ON pangolin_mailtemplate.overrides TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
