-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_aiworkspace;

CREATE TABLE IF NOT EXISTS pangolin_aiworkspace.workspaces (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  workspace_id text NOT NULL,
  template_id text NOT NULL,
  template_version text NOT NULL,
  name text NOT NULL,
  model text NOT NULL,
  instructions text NOT NULL DEFAULT '',
  enabled boolean NOT NULL DEFAULT true,
  revision bigint NOT NULL DEFAULT 1,
  created_by_kind text NOT NULL,
  created_by_id text NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  disabled_at timestamptz NULL,
  disabled_by_kind text NOT NULL DEFAULT '',
  disabled_by_id text NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, scope_kind, scope_id, workspace_id)
);

CREATE TABLE IF NOT EXISTS pangolin_aiworkspace.tool_policies (
  tenant_id text NOT NULL DEFAULT '',
  scope_kind text NOT NULL DEFAULT '',
  scope_id text NOT NULL DEFAULT '',
  workspace_id text NOT NULL DEFAULT '',
  tool_name text NOT NULL,
  enabled boolean NULL,
  requires_approval boolean NULL,
  revision bigint NOT NULL DEFAULT 1,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, workspace_id, tool_name)
);

CREATE INDEX IF NOT EXISTS idx_aiworkspace_tool_policies_lookup
  ON pangolin_aiworkspace.tool_policies (tenant_id, scope_kind, scope_id, workspace_id);

CREATE TABLE IF NOT EXISTS pangolin_aiworkspace.mcp_connections (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  connection_id text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  name text NOT NULL,
  transport text NOT NULL,
  endpoint_url text NOT NULL DEFAULT '',
  command text NOT NULL DEFAULT '',
  args_json text NOT NULL DEFAULT '[]',
  secret_ref text NOT NULL DEFAULT '',
  enabled boolean NOT NULL DEFAULT true,
  revision bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, connection_id)
);

ALTER TABLE pangolin_aiworkspace.workspaces ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiworkspace.workspaces FORCE ROW LEVEL SECURITY;
CREATE POLICY aiworkspace_workspaces_app ON pangolin_aiworkspace.workspaces TO pangolin_app
  USING (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  )
  WITH CHECK (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  );
CREATE POLICY aiworkspace_workspaces_worker ON pangolin_aiworkspace.workspaces TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_aiworkspace.tool_policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiworkspace.tool_policies FORCE ROW LEVEL SECURITY;
CREATE POLICY aiworkspace_tool_policies_app_select ON pangolin_aiworkspace.tool_policies
  FOR SELECT TO pangolin_app
  USING (
    tenant_id = ''
    OR (
      tenant_id = current_setting('app.tenant_id', true)
      AND (
        (scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
        OR scope_kind IN ('tenant', 'org.enterprise')
      )
    )
  );
CREATE POLICY aiworkspace_tool_policies_app_insert ON pangolin_aiworkspace.tool_policies
  FOR INSERT TO pangolin_app
  WITH CHECK (
    (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND COALESCE(current_setting('app.scope_kind', true), '') = '')
    OR (
      tenant_id = current_setting('app.tenant_id', true)
      AND scope_kind = current_setting('app.scope_kind', true)
      AND scope_id = current_setting('app.scope_id', true)
    )
  );
CREATE POLICY aiworkspace_tool_policies_app_update ON pangolin_aiworkspace.tool_policies
  FOR UPDATE TO pangolin_app
  USING (
    (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND COALESCE(current_setting('app.scope_kind', true), '') = '')
    OR (
      tenant_id = current_setting('app.tenant_id', true)
      AND scope_kind = current_setting('app.scope_kind', true)
      AND scope_id = current_setting('app.scope_id', true)
    )
  )
  WITH CHECK (
    (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND COALESCE(current_setting('app.scope_kind', true), '') = '')
    OR (
      tenant_id = current_setting('app.tenant_id', true)
      AND scope_kind = current_setting('app.scope_kind', true)
      AND scope_id = current_setting('app.scope_id', true)
    )
  );
CREATE POLICY aiworkspace_tool_policies_app_delete ON pangolin_aiworkspace.tool_policies
  FOR DELETE TO pangolin_app
  USING (
    (tenant_id = '' AND scope_kind = '' AND scope_id = '' AND COALESCE(current_setting('app.scope_kind', true), '') = '')
    OR (
      tenant_id = current_setting('app.tenant_id', true)
      AND scope_kind = current_setting('app.scope_kind', true)
      AND scope_id = current_setting('app.scope_id', true)
    )
  );
CREATE POLICY aiworkspace_tool_policies_worker ON pangolin_aiworkspace.tool_policies TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_aiworkspace.mcp_connections ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiworkspace.mcp_connections FORCE ROW LEVEL SECURITY;
CREATE POLICY aiworkspace_mcp_connections_app ON pangolin_aiworkspace.mcp_connections TO pangolin_app
  USING (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  )
  WITH CHECK (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  );
CREATE POLICY aiworkspace_mcp_connections_worker ON pangolin_aiworkspace.mcp_connections TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_aiworkspace TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_aiworkspace.workspaces, pangolin_aiworkspace.tool_policies, pangolin_aiworkspace.mcp_connections TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
