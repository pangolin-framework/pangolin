-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_identity_oidc_providers` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `provider_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(191) NOT NULL,
  `issuer_url` VARCHAR(512) NOT NULL,
  `client_id` VARCHAR(255) NOT NULL,
  `client_secret_enc` TEXT NOT NULL,
  `redirect_url` VARCHAR(512) NOT NULL,
  `scopes_json` TEXT NOT NULL,
  `group_claim` VARCHAR(128) NOT NULL DEFAULT 'groups',
  `group_role_map_json` TEXT NOT NULL,
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_identity_oidc_links` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `provider_id` VARCHAR(128) NOT NULL,
  `external_subject` VARCHAR(255) NOT NULL,
  `account_id` VARCHAR(128) NOT NULL,
  `email` VARCHAR(191) NOT NULL DEFAULT '',
  `linked_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`, `external_subject`),
  KEY `idx_identity_oidc_links_account` (`tenant_id`, `account_id`),
  CONSTRAINT `fk_identity_oidc_links_prov` FOREIGN KEY (`tenant_id`, `provider_id`)
    REFERENCES `pangolin_identity_oidc_providers` (`tenant_id`, `provider_id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
