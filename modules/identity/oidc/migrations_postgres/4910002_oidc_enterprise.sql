-- +goose Up
ALTER TABLE pangolin_identity.oidc_providers
  ADD COLUMN IF NOT EXISTS ca_pem text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS insecure_skip_verify boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS allowed_groups_json text NOT NULL DEFAULT '[]',
  ADD COLUMN IF NOT EXISTS registration_mode text NOT NULL DEFAULT '' CHECK (registration_mode IN ('', 'auto', 'approval', 'disabled'));
-- +goose Down
SELECT 1;
