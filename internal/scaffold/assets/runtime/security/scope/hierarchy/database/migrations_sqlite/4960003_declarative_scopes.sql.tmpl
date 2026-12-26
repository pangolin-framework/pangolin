-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_scopes_nodes (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  slug TEXT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  visibility TEXT NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'internal', 'public')),
  state TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'suspended', 'archived', 'ownerless')),
  version INTEGER NOT NULL DEFAULT 1,
  parent_links_json TEXT NOT NULL DEFAULT '[]',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id),
  UNIQUE (tenant_id, scope_kind, slug),
  FOREIGN KEY (tenant_id, scope_kind, scope_id)
    REFERENCES pangolin_resource_scopes (tenant_id, scope_kind, scope_id)
    ON DELETE RESTRICT
);

CREATE TABLE IF NOT EXISTS pangolin_scopes_memberships (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  principal_kind TEXT NOT NULL CHECK (principal_kind IN ('user', 'service')),
  principal_id TEXT NOT NULL,
  role TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'revoked')),
  version INTEGER NOT NULL DEFAULT 1,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id),
  FOREIGN KEY (tenant_id, scope_kind, scope_id)
    REFERENCES pangolin_scopes_nodes (tenant_id, scope_kind, scope_id)
    ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_scopes_nodes_tenant_kind_state
  ON pangolin_scopes_nodes (tenant_id, scope_kind, state);

CREATE INDEX IF NOT EXISTS idx_scopes_memberships_principal
  ON pangolin_scopes_memberships (tenant_id, principal_kind, principal_id, state);

-- +goose Down
SELECT 1;
