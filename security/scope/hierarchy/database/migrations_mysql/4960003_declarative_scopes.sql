-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_scopes_nodes (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  slug VARCHAR(128) COLLATE utf8mb4_bin NULL,
  display_name VARCHAR(255) NOT NULL DEFAULT '',
  visibility VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'private',
  state VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'active',
  version BIGINT NOT NULL DEFAULT 1,
  parent_links_json TEXT NOT NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id),
  UNIQUE KEY uq_scopes_nodes_slug (tenant_id, scope_kind, slug),
  KEY idx_scopes_nodes_tenant_kind_state (tenant_id, scope_kind, state),
  CONSTRAINT fk_scopes_nodes_catalog FOREIGN KEY (tenant_id, scope_kind, scope_id)
    REFERENCES pangolin_resource_scopes (tenant_id, scope_kind, scope_id)
    ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_scopes_memberships (
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  principal_kind VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  principal_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  role VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  state VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT 'active',
  version BIGINT NOT NULL DEFAULT 1,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id),
  KEY idx_scopes_memberships_principal (tenant_id, principal_kind, principal_id, state),
  CONSTRAINT fk_scopes_memberships_node FOREIGN KEY (tenant_id, scope_kind, scope_id)
    REFERENCES pangolin_scopes_nodes (tenant_id, scope_kind, scope_id)
    ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
