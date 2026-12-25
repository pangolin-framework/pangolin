-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_scopes;
GRANT USAGE ON SCHEMA pangolin_scopes TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_scopes.nodes (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  slug text NULL,
  display_name text NOT NULL DEFAULT '',
  visibility text NOT NULL DEFAULT 'private',
  state text NOT NULL DEFAULT 'active',
  version bigint NOT NULL DEFAULT 1,
  parent_links_json text NOT NULL DEFAULT '[]',
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id),
  UNIQUE (tenant_id, scope_kind, slug),
  CHECK (visibility IN ('private', 'internal', 'public')),
  CHECK (state IN ('active', 'suspended', 'archived', 'ownerless')),
  FOREIGN KEY (tenant_id, scope_kind, scope_id)
    REFERENCES pangolin.resource_scopes (tenant_id, scope_kind, scope_id)
    ON DELETE RESTRICT
);

CREATE TABLE IF NOT EXISTS pangolin_scopes.memberships (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  principal_kind text NOT NULL,
  principal_id text NOT NULL,
  role text NOT NULL,
  state text NOT NULL DEFAULT 'active',
  version bigint NOT NULL DEFAULT 1,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id),
  CHECK (principal_kind IN ('user', 'service')),
  CHECK (state IN ('active', 'revoked')),
  FOREIGN KEY (tenant_id, scope_kind, scope_id)
    REFERENCES pangolin_scopes.nodes (tenant_id, scope_kind, scope_id)
    ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_scopes_nodes_tenant_kind_state
  ON pangolin_scopes.nodes (tenant_id, scope_kind, state);

CREATE INDEX IF NOT EXISTS idx_scopes_memberships_principal
  ON pangolin_scopes.memberships (tenant_id, principal_kind, principal_id, state);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_scopes.nodes, pangolin_scopes.memberships TO pangolin_app;
GRANT SELECT ON pangolin_scopes.nodes, pangolin_scopes.memberships TO pangolin_worker;

ALTER TABLE pangolin_scopes.nodes ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_scopes.nodes FORCE ROW LEVEL SECURITY;
CREATE POLICY scopes_nodes_app ON pangolin_scopes.nodes TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY scopes_nodes_worker ON pangolin_scopes.nodes FOR SELECT TO pangolin_worker
  USING (true);

ALTER TABLE pangolin_scopes.memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_scopes.memberships FORCE ROW LEVEL SECURITY;
CREATE POLICY scopes_memberships_app ON pangolin_scopes.memberships TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY scopes_memberships_worker ON pangolin_scopes.memberships FOR SELECT TO pangolin_worker
  USING (true);

-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_scope_authority') THEN
    EXECUTE 'GRANT USAGE ON SCHEMA pangolin_scopes TO pangolin_scope_authority';
    EXECUTE 'GRANT SELECT ON pangolin_scopes.nodes, pangolin_scopes.memberships TO pangolin_scope_authority';
    EXECUTE 'CREATE POLICY scopes_nodes_authority ON pangolin_scopes.nodes FOR SELECT TO pangolin_scope_authority USING (true)';
    EXECUTE 'CREATE POLICY scopes_memberships_authority ON pangolin_scopes.memberships FOR SELECT TO pangolin_scope_authority USING (true)';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
