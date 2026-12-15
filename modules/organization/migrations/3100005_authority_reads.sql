-- +goose Up
-- The independent snapshot joins the local Tenant projection and catalog
-- before an application transaction can bind its tenant. No business grants.
GRANT USAGE ON SCHEMA pangolin, pangolin_security TO pangolin_scope_authority;
GRANT SELECT ON pangolin.resource_scopes, pangolin_security.tenant_memberships
  TO pangolin_scope_authority;
CREATE POLICY pangolin_organization_catalog_read ON pangolin.resource_scopes
  FOR SELECT TO pangolin_scope_authority
  USING (scope_kind IN ('org.enterprise', 'org.organization'));

-- +goose Down
SELECT 1;
