-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_blob;

CREATE TABLE IF NOT EXISTS pangolin_blob.objects (
  id text PRIMARY KEY,
  container text NOT NULL,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  logical_name text NOT NULL,
  storage_key text NOT NULL UNIQUE,
  content_type text NOT NULL,
  size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
  sha256 text NOT NULL,
  state text NOT NULL CHECK (state IN ('staged', 'committed', 'deleting')),
  expires_at timestamptz,
  created_at timestamptz NOT NULL,
  committed_at timestamptz
);

CREATE INDEX IF NOT EXISTS idx_blob_objects_owner
  ON pangolin_blob.objects (tenant_id, container, state);

CREATE INDEX IF NOT EXISTS idx_blob_objects_orphans
  ON pangolin_blob.objects (state, expires_at);

ALTER TABLE pangolin_blob.objects ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_blob.objects FORCE ROW LEVEL SECURITY;
CREATE POLICY blob_owner ON pangolin_blob.objects TO pangolin_app
  USING (
    tenant_id = '_host'
    OR (tenant_id = current_setting('app.tenant_id', true)
        AND scope_kind = current_setting('app.scope_kind', true)
        AND scope_id = current_setting('app.scope_id', true))
  )
  WITH CHECK (
    tenant_id = '_host'
    OR (tenant_id = current_setting('app.tenant_id', true)
        AND scope_kind = current_setting('app.scope_kind', true)
        AND scope_id = current_setting('app.scope_id', true))
  );
CREATE POLICY blob_worker ON pangolin_blob.objects TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_blob TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_blob.objects TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
