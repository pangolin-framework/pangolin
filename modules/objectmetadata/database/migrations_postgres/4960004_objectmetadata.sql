-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_objectmetadata;
GRANT USAGE ON SCHEMA pangolin_objectmetadata TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_objectmetadata.entries (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  object_type text NOT NULL,
  object_id varchar(128) NOT NULL,
  namespace text NOT NULL,
  meta_key text NOT NULL,
  meta_value varchar(500) NOT NULL,
  updated_by text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key),
  CHECK (btrim(object_id) = object_id AND char_length(object_id) > 0)
);

CREATE INDEX IF NOT EXISTS idx_objmeta_lookup
  ON pangolin_objectmetadata.entries (tenant_id, scope_kind, scope_id, object_type, namespace, meta_key, meta_value);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_objectmetadata.entries TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_objectmetadata.entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objectmetadata.entries FORCE ROW LEVEL SECURITY;
CREATE POLICY objmeta_app ON pangolin_objectmetadata.entries TO pangolin_app
  USING (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  )
  WITH CHECK (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  );
CREATE POLICY objmeta_worker ON pangolin_objectmetadata.entries TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
