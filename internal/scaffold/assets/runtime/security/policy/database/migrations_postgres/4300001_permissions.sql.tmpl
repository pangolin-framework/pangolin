-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_security;

CREATE TABLE IF NOT EXISTS pangolin_security.roles (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  role_id text NOT NULL,
  name text NOT NULL,
  name_norm text NOT NULL,
  description text NOT NULL DEFAULT '',
  is_static boolean NOT NULL DEFAULT false,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, role_id),
  UNIQUE (tenant_id, scope_kind, scope_id, name_norm)
);

CREATE TABLE IF NOT EXISTS pangolin_security.role_assignments (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  principal_kind text NOT NULL CHECK (principal_kind IN ('user', 'service')),
  principal_id text NOT NULL,
  role_id text NOT NULL,
  assigned_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id),
  FOREIGN KEY (tenant_id, scope_kind, scope_id, role_id)
    REFERENCES pangolin_security.roles (tenant_id, scope_kind, scope_id, role_id)
);

CREATE INDEX IF NOT EXISTS idx_role_assignments_role
  ON pangolin_security.role_assignments (tenant_id, scope_kind, scope_id, role_id);

CREATE TABLE IF NOT EXISTS pangolin_security.permission_grants (
  tenant_id text NOT NULL DEFAULT '',
  scope_kind text NOT NULL DEFAULT '',
  scope_id text NOT NULL DEFAULT '',
  provider text NOT NULL CHECK (provider IN ('user', 'role', 'tenant', 'system')),
  provider_key text NOT NULL,
  permission text NOT NULL,
  decision text NOT NULL CHECK (decision IN ('allow', 'deny')),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, provider, provider_key, permission)
);

CREATE INDEX IF NOT EXISTS idx_permission_grants_lookup
  ON pangolin_security.permission_grants (tenant_id, scope_kind, scope_id, permission);

GRANT USAGE ON SCHEMA pangolin_security TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_security.roles, pangolin_security.role_assignments, pangolin_security.permission_grants TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
