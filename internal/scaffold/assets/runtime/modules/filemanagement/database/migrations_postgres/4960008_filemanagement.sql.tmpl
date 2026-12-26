-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_filemanagement;
GRANT USAGE ON SCHEMA pangolin_filemanagement TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_filemanagement.entries (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('file', 'directory')),
  parent_id text NULL REFERENCES pangolin_filemanagement.entries (id) ON DELETE RESTRICT,
  name text NOT NULL,
  normalized_name text NOT NULL,
  active_name_key text NULL,
  storage_key text NOT NULL DEFAULT '',
  content_type text NOT NULL DEFAULT '',
  size_bytes bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
  sha256 text NOT NULL DEFAULT '',
  state text NOT NULL DEFAULT 'ready' CHECK (state IN ('pending', 'ready', 'failed')),
  deleted_at timestamptz NULL,
  deleted_batch_at timestamptz NULL,
  created_by text NOT NULL DEFAULT '',
  version bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_fm_active_name
  ON pangolin_filemanagement.entries (tenant_id, scope_kind, scope_id, active_name_key)
  WHERE active_name_key IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_fm_parent
  ON pangolin_filemanagement.entries (tenant_id, scope_kind, scope_id, parent_id, deleted_at);

CREATE TABLE IF NOT EXISTS pangolin_filemanagement.quotas (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  used_bytes bigint NOT NULL DEFAULT 0 CHECK (used_bytes >= 0),
  reserved_bytes bigint NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id)
);

CREATE TABLE IF NOT EXISTS pangolin_filemanagement.reservations (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  entry_id text NOT NULL,
  reserved_bytes bigint NOT NULL CHECK (reserved_bytes >= 0),
  principal_id text NOT NULL,
  state text NOT NULL CHECK (state IN ('active', 'consumed', 'released')),
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL
);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_filemanagement.entries, pangolin_filemanagement.quotas, pangolin_filemanagement.reservations TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_filemanagement.entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_filemanagement.entries FORCE ROW LEVEL SECURITY;
CREATE POLICY fm_entries_app ON pangolin_filemanagement.entries TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY fm_entries_worker ON pangolin_filemanagement.entries TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_filemanagement.quotas ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_filemanagement.quotas FORCE ROW LEVEL SECURITY;
CREATE POLICY fm_quotas_app ON pangolin_filemanagement.quotas TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY fm_quotas_worker ON pangolin_filemanagement.quotas TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_filemanagement.reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_filemanagement.reservations FORCE ROW LEVEL SECURITY;
CREATE POLICY fm_res_app ON pangolin_filemanagement.reservations TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY fm_res_worker ON pangolin_filemanagement.reservations TO pangolin_worker USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
