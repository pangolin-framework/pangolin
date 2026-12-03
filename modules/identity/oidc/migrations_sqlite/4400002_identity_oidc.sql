-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_identity_oidc_providers` (
  `tenant_id` TEXT NOT NULL,
  `provider_id` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `issuer_url` TEXT NOT NULL,
  `client_id` TEXT NOT NULL,
  `client_secret_enc` TEXT NOT NULL,
  `redirect_url` TEXT NOT NULL,
  `scopes_json` TEXT NOT NULL DEFAULT '["openid","email","profile"]',
  `group_claim` TEXT NOT NULL DEFAULT 'groups',
  `group_role_map_json` TEXT NOT NULL DEFAULT '{}',
  `enabled` INTEGER NOT NULL DEFAULT 1 CHECK (`enabled` IN (0, 1)),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`)
);

CREATE TABLE IF NOT EXISTS `pangolin_identity_oidc_links` (
  `tenant_id` TEXT NOT NULL,
  `provider_id` TEXT NOT NULL,
  `external_subject` TEXT NOT NULL,
  `account_id` TEXT NOT NULL,
  `email` TEXT NOT NULL DEFAULT '',
  `linked_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`, `external_subject`),
  FOREIGN KEY (`tenant_id`, `provider_id`) REFERENCES `pangolin_identity_oidc_providers` (`tenant_id`, `provider_id`) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS `idx_identity_oidc_links_account`
  ON `pangolin_identity_oidc_links` (`tenant_id`, `account_id`);
-- +goose Down
SELECT 1;
