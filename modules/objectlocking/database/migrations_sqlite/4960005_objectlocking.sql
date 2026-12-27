-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_objectlocking_locks (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  object_type TEXT NOT NULL,
  object_id TEXT NOT NULL CHECK (trim(object_id) = object_id AND length(object_id) > 0 AND length(object_id) <= 128),
  token_hash TEXT NOT NULL,
  holder_principal_kind TEXT NOT NULL,
  holder_principal_id TEXT NOT NULL,
  acquired_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id)
);

CREATE INDEX IF NOT EXISTS idx_objlock_expires
  ON pangolin_objectlocking_locks (expires_at);

-- +goose Down
SELECT 1;
