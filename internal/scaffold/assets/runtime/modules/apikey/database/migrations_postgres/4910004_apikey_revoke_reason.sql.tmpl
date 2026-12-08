-- +goose Up
ALTER TABLE pangolin_security.api_keys
  ADD COLUMN IF NOT EXISTS revoke_reason text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_api_keys_creator
  ON pangolin_security.api_keys (tenant_id, scope_kind, scope_id, creator_kind, creator_id);
-- +goose Down
SELECT 1;
