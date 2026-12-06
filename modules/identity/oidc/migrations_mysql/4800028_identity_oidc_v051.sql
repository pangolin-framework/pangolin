-- +goose Up
ALTER TABLE `pangolin_identity_oidc_links`
  DROP FOREIGN KEY `fk_identity_oidc_links_prov`;

ALTER TABLE `pangolin_identity_oidc_links`
  ADD COLUMN `synced_roles_json` TEXT NULL AFTER `email`;

UPDATE `pangolin_identity_oidc_links`
SET `synced_roles_json` = '[]'
WHERE `synced_roles_json` IS NULL;

ALTER TABLE `pangolin_identity_oidc_links`
  MODIFY COLUMN `synced_roles_json` TEXT NOT NULL,
  MODIFY COLUMN `email` VARCHAR(255) NOT NULL DEFAULT '';

ALTER TABLE `pangolin_identity_oidc_providers`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_identity_oidc_links`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

ALTER TABLE `pangolin_identity_oidc_links`
  ADD CONSTRAINT `fk_identity_oidc_links_prov` FOREIGN KEY (`tenant_id`, `provider_id`)
    REFERENCES `pangolin_identity_oidc_providers` (`tenant_id`, `provider_id`) ON DELETE CASCADE;
-- +goose Down
SELECT 1;
