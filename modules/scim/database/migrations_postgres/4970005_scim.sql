-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_scim;
GRANT USAGE ON SCHEMA pangolin_scim TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_scim.users (
  tenant_id text NOT NULL,
  id varchar(128) NOT NULL,
  account_id varchar(128) NOT NULL DEFAULT '',
  user_name varchar(255) NOT NULL,
  user_name_norm varchar(255) NOT NULL,
  external_id varchar(255) NOT NULL DEFAULT '',
  external_id_norm varchar(255) NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true,
  display_name varchar(255) NOT NULL DEFAULT '',
  display_name_norm varchar(255) NOT NULL DEFAULT '',
  primary_email varchar(255) NOT NULL DEFAULT '',
  primary_email_norm varchar(255) NOT NULL DEFAULT '',
  resource_json text NOT NULL,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, user_name_norm)
);

CREATE INDEX IF NOT EXISTS idx_scim_users_external
  ON pangolin_scim.users (tenant_id, external_id_norm);
CREATE INDEX IF NOT EXISTS idx_scim_users_email
  ON pangolin_scim.users (tenant_id, primary_email_norm);
CREATE INDEX IF NOT EXISTS idx_scim_users_display
  ON pangolin_scim.users (tenant_id, display_name_norm);
CREATE INDEX IF NOT EXISTS idx_scim_users_active
  ON pangolin_scim.users (tenant_id, active);

CREATE TABLE IF NOT EXISTS pangolin_scim.groups (
  tenant_id text NOT NULL,
  id varchar(128) NOT NULL,
  display_name varchar(255) NOT NULL,
  display_name_norm varchar(255) NOT NULL,
  external_id varchar(255) NOT NULL DEFAULT '',
  external_id_norm varchar(255) NOT NULL DEFAULT '',
  role_ids_json text NOT NULL DEFAULT '[]',
  resource_json text NOT NULL,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, id),
  UNIQUE (tenant_id, display_name_norm)
);

CREATE INDEX IF NOT EXISTS idx_scim_groups_external
  ON pangolin_scim.groups (tenant_id, external_id_norm);

CREATE TABLE IF NOT EXISTS pangolin_scim.group_members (
  tenant_id text NOT NULL,
  group_id varchar(128) NOT NULL,
  user_id varchar(128) NOT NULL,
  display varchar(255) NOT NULL DEFAULT '',
  member_type varchar(32) NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, group_id, user_id),
  FOREIGN KEY (tenant_id, group_id) REFERENCES pangolin_scim.groups (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_scim_group_members_user
  ON pangolin_scim.group_members (tenant_id, user_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_scim.users,
  pangolin_scim.groups,
  pangolin_scim.group_members
TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_scim.users ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_scim.users FORCE ROW LEVEL SECURITY;
CREATE POLICY scim_users_app ON pangolin_scim.users TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY scim_users_worker ON pangolin_scim.users TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_scim.groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_scim.groups FORCE ROW LEVEL SECURITY;
CREATE POLICY scim_groups_app ON pangolin_scim.groups TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY scim_groups_worker ON pangolin_scim.groups TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_scim.group_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_scim.group_members FORCE ROW LEVEL SECURITY;
CREATE POLICY scim_group_members_app ON pangolin_scim.group_members TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY scim_group_members_worker ON pangolin_scim.group_members TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
