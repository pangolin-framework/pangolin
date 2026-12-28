-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_scim_users (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  account_id TEXT NOT NULL DEFAULT '',
  user_name TEXT NOT NULL,
  user_name_norm TEXT NOT NULL,
  external_id TEXT NOT NULL DEFAULT '',
  external_id_norm TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  display_name TEXT NOT NULL DEFAULT '',
  display_name_norm TEXT NOT NULL DEFAULT '',
  primary_email TEXT NOT NULL DEFAULT '',
  primary_email_norm TEXT NOT NULL DEFAULT '',
  resource_json TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, user_name_norm)
);

CREATE INDEX IF NOT EXISTS idx_scim_users_external
  ON pangolin_scim_users (tenant_id, external_id_norm);
CREATE INDEX IF NOT EXISTS idx_scim_users_email
  ON pangolin_scim_users (tenant_id, primary_email_norm);
CREATE INDEX IF NOT EXISTS idx_scim_users_display
  ON pangolin_scim_users (tenant_id, display_name_norm);
CREATE INDEX IF NOT EXISTS idx_scim_users_active
  ON pangolin_scim_users (tenant_id, active);

CREATE TABLE IF NOT EXISTS pangolin_scim_groups (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  display_name TEXT NOT NULL,
  display_name_norm TEXT NOT NULL,
  external_id TEXT NOT NULL DEFAULT '',
  external_id_norm TEXT NOT NULL DEFAULT '',
  role_ids_json TEXT NOT NULL DEFAULT '[]',
  resource_json TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, display_name_norm)
);

CREATE INDEX IF NOT EXISTS idx_scim_groups_external
  ON pangolin_scim_groups (tenant_id, external_id_norm);

CREATE TABLE IF NOT EXISTS pangolin_scim_group_members (
  tenant_id TEXT NOT NULL,
  group_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  display TEXT NOT NULL DEFAULT '',
  member_type TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, group_id, user_id),
  FOREIGN KEY (tenant_id, group_id) REFERENCES pangolin_scim_groups (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_scim_group_members_user
  ON pangolin_scim_group_members (tenant_id, user_id);
-- +goose Down
SELECT 1;
