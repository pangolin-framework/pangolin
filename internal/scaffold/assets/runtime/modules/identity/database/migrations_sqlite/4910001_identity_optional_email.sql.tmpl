-- +goose NO TRANSACTION
-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN IMMEDIATE;

CREATE TABLE `pangolin_identity_accounts_new` (
  `id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `unique_scope` TEXT NOT NULL,
  `username` TEXT NOT NULL,
  `username_norm` TEXT NOT NULL,
  `email` TEXT NOT NULL DEFAULT '',
  `email_norm` TEXT NULL,
  `display_name` TEXT NOT NULL DEFAULT '',
  `state` TEXT NOT NULL CHECK (`state` IN ('active', 'pending', 'suspended', 'rejected')),
  `password_hash` TEXT NOT NULL DEFAULT '',
  `revision` INTEGER NOT NULL DEFAULT 1 CHECK (`revision` >= 1),
  `totp_enabled` INTEGER NOT NULL DEFAULT 0 CHECK (`totp_enabled` IN (0, 1)),
  `totp_secret_enc` TEXT NOT NULL DEFAULT '',
  `pending_totp_secret_enc` TEXT NOT NULL DEFAULT '',
  `last_totp_step` INTEGER NOT NULL DEFAULT 0,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE (`unique_scope`, `username_norm`),
  UNIQUE (`unique_scope`, `email_norm`)
);

INSERT INTO `pangolin_identity_accounts_new` (
  `id`, `tenant_id`, `unique_scope`, `username`, `username_norm`,
  `email`, `email_norm`, `display_name`, `state`, `password_hash`,
  `revision`, `totp_enabled`, `totp_secret_enc`, `pending_totp_secret_enc`,
  `last_totp_step`, `created_at`, `updated_at`
)
SELECT
  `id`, `tenant_id`, `unique_scope`, `username`, `username_norm`,
  `email`, NULLIF(`email_norm`, ''), `display_name`, `state`, `password_hash`,
  `revision`, `totp_enabled`, `totp_secret_enc`, `pending_totp_secret_enc`,
  `last_totp_step`, `created_at`, `updated_at`
FROM `pangolin_identity_accounts`;

DROP TABLE `pangolin_identity_accounts`;
ALTER TABLE `pangolin_identity_accounts_new` RENAME TO `pangolin_identity_accounts`;

CREATE INDEX IF NOT EXISTS `idx_identity_accounts_tenant_state`
  ON `pangolin_identity_accounts` (`tenant_id`, `state`, `created_at` DESC);

PRAGMA foreign_key_check;
COMMIT;
PRAGMA foreign_keys = ON;
-- +goose Down
SELECT 1;
