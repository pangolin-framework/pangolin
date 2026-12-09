-- +goose Up
ALTER TABLE pangolin_security.api_keys
  ADD COLUMN IF NOT EXISTS authority_mode text NOT NULL DEFAULT 'independent_service'
  CHECK (authority_mode IN ('independent_service', 'creator_bound'));
-- +goose Down
SELECT 1;
