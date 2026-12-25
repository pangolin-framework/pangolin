-- +goose Up
ALTER TABLE pangolin_workflow.instances
  ADD COLUMN IF NOT EXISTS definition_version bigint NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS pangolin_workflow.definitions (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  workflow_name text NOT NULL,
  version bigint NOT NULL CHECK (version >= 1),
  spec_json text NOT NULL,
  published_by text NOT NULL DEFAULT '',
  published_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, workflow_name, version)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_workflow.definitions TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_workflow.definitions ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_workflow.definitions FORCE ROW LEVEL SECURITY;
CREATE POLICY wf_defs_app ON pangolin_workflow.definitions TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY wf_defs_worker ON pangolin_workflow.definitions TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
