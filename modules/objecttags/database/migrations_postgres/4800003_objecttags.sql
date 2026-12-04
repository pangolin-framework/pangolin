-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_objecttags;

CREATE TABLE IF NOT EXISTS pangolin_objecttags.tags (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  name text NOT NULL,
  normalized_name text NOT NULL,
  extra_json text NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  UNIQUE (tenant_id, scope_kind, scope_id, normalized_name)
);

CREATE TABLE IF NOT EXISTS pangolin_objecttags.links (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  object_type text NOT NULL,
  object_id text NOT NULL,
  tag_id text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id, tag_id)
);

CREATE INDEX IF NOT EXISTS idx_objecttags_links_reverse
  ON pangolin_objecttags.links (tenant_id, scope_kind, scope_id, tag_id, object_type, object_id);

ALTER TABLE pangolin_objecttags.tags ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objecttags.tags FORCE ROW LEVEL SECURITY;
CREATE POLICY objecttags_tags_owner ON pangolin_objecttags.tags TO pangolin_app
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
CREATE POLICY objecttags_tags_worker ON pangolin_objecttags.tags TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_objecttags.links ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objecttags.links FORCE ROW LEVEL SECURITY;
CREATE POLICY objecttags_links_owner ON pangolin_objecttags.links TO pangolin_app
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
CREATE POLICY objecttags_links_worker ON pangolin_objecttags.links TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_objecttags TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_objecttags.tags, pangolin_objecttags.links TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
