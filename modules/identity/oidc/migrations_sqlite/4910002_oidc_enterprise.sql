-- +goose Up
ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `ca_pem` TEXT NOT NULL DEFAULT '';

ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `insecure_skip_verify` INTEGER NOT NULL DEFAULT 0 CHECK (`insecure_skip_verify` IN (0, 1));

ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `allowed_groups_json` TEXT NOT NULL DEFAULT '[]';

ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `registration_mode` TEXT NOT NULL DEFAULT '' CHECK (`registration_mode` IN ('', 'auto', 'approval', 'disabled'));
-- +goose Down
SELECT 1;
