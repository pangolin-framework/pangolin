-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_sharelink;

CREATE TABLE IF NOT EXISTS pangolin_sharelink.links (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  created_by text NOT NULL,
  resource_type text NOT NULL,
  resource_id text NOT NULL,
  allowed_actions_json text NOT NULL,
  token_hash text NOT NULL UNIQUE,
  allow_anonymous boolean NOT NULL DEFAULT false,
  max_uses bigint NOT NULL DEFAULT 0 CHECK (max_uses >= 0),
  used_count bigint NOT NULL DEFAULT 0 CHECK (used_count >= 0),
  expires_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sharelink_owner_res
  ON pangolin_sharelink.links (tenant_id, scope_kind, scope_id, resource_type, resource_id);

ALTER TABLE pangolin_sharelink.links ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_sharelink.links FORCE ROW LEVEL SECURITY;
CREATE POLICY sharelink_owner ON pangolin_sharelink.links TO pangolin_app
  USING (
    (tenant_id = current_setting('app.tenant_id', true)
      AND scope_kind = current_setting('app.scope_kind', true)
      AND scope_id = current_setting('app.scope_id', true))
  )
  WITH CHECK (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  );
CREATE POLICY sharelink_worker ON pangolin_sharelink.links TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_sharelink TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_sharelink.links TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
