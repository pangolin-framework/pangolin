-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_objectversioning;

CREATE TABLE IF NOT EXISTS pangolin_objectversioning.versions (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  object_type text NOT NULL,
  object_id text NOT NULL,
  number bigint NOT NULL CHECK (number >= 1),
  content text NOT NULL,
  content_hash text NOT NULL,
  effective_from timestamptz NULL,
  restored_from_version_id text NOT NULL DEFAULT '',
  actor_id text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  UNIQUE (tenant_id, object_type, object_id, number)
);

CREATE INDEX IF NOT EXISTS idx_objver_versions_asof
  ON pangolin_objectversioning.versions (tenant_id, object_type, object_id, effective_from DESC);

CREATE TABLE IF NOT EXISTS pangolin_objectversioning.labels (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  object_type text NOT NULL,
  object_id text NOT NULL,
  label text NOT NULL,
  version_id text NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, object_type, object_id, label)
);

CREATE TABLE IF NOT EXISTS pangolin_objectversioning.pins (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  version_id text NOT NULL,
  holder text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, version_id, holder)
);

ALTER TABLE pangolin_objectversioning.versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objectversioning.versions FORCE ROW LEVEL SECURITY;
CREATE POLICY objver_versions_owner ON pangolin_objectversioning.versions TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY objver_versions_worker ON pangolin_objectversioning.versions TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_objectversioning.labels ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objectversioning.labels FORCE ROW LEVEL SECURITY;
CREATE POLICY objver_labels_owner ON pangolin_objectversioning.labels TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY objver_labels_worker ON pangolin_objectversioning.labels TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_objectversioning.pins ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objectversioning.pins FORCE ROW LEVEL SECURITY;
CREATE POLICY objver_pins_owner ON pangolin_objectversioning.pins TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY objver_pins_worker ON pangolin_objectversioning.pins TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_objectversioning TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_objectversioning.versions, pangolin_objectversioning.labels, pangolin_objectversioning.pins TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
