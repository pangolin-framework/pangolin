-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_objectlocking;
GRANT USAGE ON SCHEMA pangolin_objectlocking TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_objectlocking.locks (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  object_type text NOT NULL,
  object_id varchar(128) NOT NULL,
  token_hash varchar(64) NOT NULL,
  holder_principal_kind text NOT NULL,
  holder_principal_id text NOT NULL,
  acquired_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  reason text NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id),
  CHECK (btrim(object_id) = object_id AND char_length(object_id) > 0)
);

CREATE INDEX IF NOT EXISTS idx_objlock_expires
  ON pangolin_objectlocking.locks (expires_at);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_objectlocking.locks TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_objectlocking.locks ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_objectlocking.locks FORCE ROW LEVEL SECURITY;
CREATE POLICY objlock_app ON pangolin_objectlocking.locks TO pangolin_app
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
CREATE POLICY objlock_worker ON pangolin_objectlocking.locks TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
