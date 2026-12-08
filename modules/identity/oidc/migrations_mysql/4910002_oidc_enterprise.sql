-- +goose Up
ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `ca_pem` TEXT NULL AFTER `group_role_map_json`,
  ADD COLUMN `insecure_skip_verify` TINYINT(1) NOT NULL DEFAULT 0 AFTER `ca_pem`,
  ADD COLUMN `allowed_groups_json` TEXT NULL AFTER `insecure_skip_verify`,
  ADD COLUMN `registration_mode` VARCHAR(32) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '' AFTER `allowed_groups_json`,
  ADD CONSTRAINT `chk_oidc_providers_reg_mode` CHECK (`registration_mode` IN ('', 'auto', 'approval', 'disabled'));

UPDATE `pangolin_identity_oidc_providers`
SET `ca_pem` = ''
WHERE `ca_pem` IS NULL;

UPDATE `pangolin_identity_oidc_providers`
SET `allowed_groups_json` = '[]'
WHERE `allowed_groups_json` IS NULL;

ALTER TABLE `pangolin_identity_oidc_providers`
  MODIFY COLUMN `ca_pem` TEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  MODIFY COLUMN `allowed_groups_json` TEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL;
-- +goose Down
SELECT 1;
