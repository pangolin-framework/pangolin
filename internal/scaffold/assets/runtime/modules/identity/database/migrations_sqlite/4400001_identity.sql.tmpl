-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_identity_accounts` (
  `id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `unique_scope` TEXT NOT NULL,
  `username` TEXT NOT NULL,
  `username_norm` TEXT NOT NULL,
  `email` TEXT NOT NULL,
  `email_norm` TEXT NOT NULL,
  `display_name` TEXT NOT NULL DEFAULT '',
  `state` TEXT NOT NULL CHECK (`state` IN ('active', 'pending', 'suspended', 'rejected')),
  `password_hash` TEXT NOT NULL DEFAULT '',
  `revision` INTEGER NOT NULL DEFAULT 1 CHECK (`revision` >= 1),
  `totp_enabled` INTEGER NOT NULL DEFAULT 0 CHECK (`totp_enabled` IN (0, 1)),
  `totp_secret_enc` TEXT NOT NULL DEFAULT '',
  `last_totp_step` INTEGER NOT NULL DEFAULT 0,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE (`unique_scope`, `username_norm`),
  UNIQUE (`unique_scope`, `email_norm`)
);

CREATE INDEX IF NOT EXISTS `idx_identity_accounts_tenant_state`
  ON `pangolin_identity_accounts` (`tenant_id`, `state`, `created_at` DESC);

CREATE TABLE IF NOT EXISTS `pangolin_identity_totp_recovery_codes` (
  `tenant_id` TEXT NOT NULL,
  `account_id` TEXT NOT NULL,
  `code_hash` TEXT NOT NULL,
  `used_at` TEXT NULL,
  PRIMARY KEY (`tenant_id`, `account_id`, `code_hash`),
  FOREIGN KEY (`tenant_id`, `account_id`) REFERENCES `pangolin_identity_accounts` (`tenant_id`, `id`) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS `pangolin_identity_sessions` (
  `id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `account_id` TEXT NOT NULL,
  `token_hash` TEXT NOT NULL UNIQUE,
  `client_ip` TEXT NOT NULL DEFAULT '',
  `user_agent` TEXT NOT NULL DEFAULT '',
  `revoked` INTEGER NOT NULL DEFAULT 0 CHECK (`revoked` IN (0, 1)),
  `expires_at` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  `last_seen_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  FOREIGN KEY (`tenant_id`, `account_id`) REFERENCES `pangolin_identity_accounts` (`tenant_id`, `id`) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS `idx_identity_sessions_account`
  ON `pangolin_identity_sessions` (`tenant_id`, `account_id`, `revoked`);

CREATE TABLE IF NOT EXISTS `pangolin_identity_refresh_tokens` (
  `id` TEXT PRIMARY KEY,
  `family_id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `account_id` TEXT NOT NULL,
  `session_id` TEXT NOT NULL,
  `token_hash` TEXT NOT NULL UNIQUE,
  `used_at` TEXT NULL,
  `revoked` INTEGER NOT NULL DEFAULT 0 CHECK (`revoked` IN (0, 1)),
  `expires_at` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  FOREIGN KEY (`tenant_id`, `session_id`) REFERENCES `pangolin_identity_sessions` (`tenant_id`, `id`) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS `idx_identity_refresh_family`
  ON `pangolin_identity_refresh_tokens` (`family_id`);

CREATE INDEX IF NOT EXISTS `idx_identity_refresh_account`
  ON `pangolin_identity_refresh_tokens` (`tenant_id`, `account_id`);

CREATE TABLE IF NOT EXISTS `pangolin_identity_security_events` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `account_id` TEXT NOT NULL DEFAULT '',
  `kind` TEXT NOT NULL,
  `client_ip` TEXT NOT NULL DEFAULT '',
  `details` TEXT NOT NULL DEFAULT '',
  `created_at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_identity_security_events_tenant`
  ON `pangolin_identity_security_events` (`tenant_id`, `created_at` DESC);
-- +goose Down
SELECT 1;
