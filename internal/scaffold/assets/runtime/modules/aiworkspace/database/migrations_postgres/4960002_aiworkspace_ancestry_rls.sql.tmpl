-- +goose Up
-- Allow pangolin_app to SELECT same-tenant parent/ancestor tool_policies rows
-- so custom and parallel scope hierarchies resolve inherited AI tool ceilings.
-- INSERT, UPDATE, and DELETE remain strictly exact-owner scoped.
DROP POLICY IF EXISTS aiworkspace_tool_policies_app_select ON pangolin_aiworkspace.tool_policies;
CREATE POLICY aiworkspace_tool_policies_app_select ON pangolin_aiworkspace.tool_policies
  FOR SELECT TO pangolin_app
  USING (
    tenant_id = ''
    OR tenant_id = current_setting('app.tenant_id', true)
  );

-- +goose Down
DROP POLICY IF EXISTS aiworkspace_tool_policies_app_select ON pangolin_aiworkspace.tool_policies;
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
