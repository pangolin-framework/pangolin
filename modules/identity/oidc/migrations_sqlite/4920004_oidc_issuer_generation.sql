-- +goose Up
ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `generation` INTEGER NOT NULL DEFAULT 1 CHECK (`generation` >= 1);

CREATE TABLE `pangolin_identity_oidc_links_v4920004` (
  `tenant_id` TEXT NOT NULL,
  `provider_id` TEXT NOT NULL,
  `provider_generation` INTEGER NOT NULL DEFAULT 1 CHECK (`provider_generation` >= 1),
  `issuer_url` TEXT NOT NULL DEFAULT '',
  `external_subject` TEXT NOT NULL,
  `account_id` TEXT NOT NULL,
  `email` TEXT NOT NULL DEFAULT '',
  `synced_roles_json` TEXT NOT NULL DEFAULT '[]',
  `linked_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `provider_id`, `provider_generation`, `external_subject`),
  FOREIGN KEY (`tenant_id`, `provider_id`) REFERENCES `pangolin_identity_oidc_providers` (`tenant_id`, `provider_id`) ON DELETE CASCADE
);

INSERT INTO `pangolin_identity_oidc_links_v4920004` (
  `tenant_id`, `provider_id`, `provider_generation`, `issuer_url`,
  `external_subject`, `account_id`, `email`, `synced_roles_json`, `linked_at`
)
SELECT
  l.`tenant_id`,
  l.`provider_id`,
  COALESCE(p.`generation`, 1),
  COALESCE(p.`issuer_url`, ''),
  l.`external_subject`,
  l.`account_id`,
  l.`email`,
  l.`synced_roles_json`,
  l.`linked_at`
FROM `pangolin_identity_oidc_links` l
LEFT JOIN `pangolin_identity_oidc_providers` p
  ON l.`tenant_id` = p.`tenant_id` AND l.`provider_id` = p.`provider_id`;

DROP TABLE `pangolin_identity_oidc_links`;

ALTER TABLE `pangolin_identity_oidc_links_v4920004` RENAME TO `pangolin_identity_oidc_links`;

CREATE INDEX IF NOT EXISTS `idx_identity_oidc_links_account`
  ON `pangolin_identity_oidc_links` (`tenant_id`, `account_id`);

CREATE INDEX IF NOT EXISTS `idx_identity_oidc_links_provider_gen`
  ON `pangolin_identity_oidc_links` (`tenant_id`, `provider_id`, `provider_generation`);
-- +goose Down
SELECT 1;
