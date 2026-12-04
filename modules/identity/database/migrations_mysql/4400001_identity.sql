-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_identity_accounts` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `unique_scope` VARCHAR(128) NOT NULL,
  `username` VARCHAR(128) NOT NULL,
  `username_norm` VARCHAR(128) NOT NULL,
  `email` VARCHAR(191) NOT NULL,
  `email_norm` VARCHAR(191) NOT NULL,
  `display_name` VARCHAR(191) NOT NULL DEFAULT '',
  `state` VARCHAR(32) NOT NULL,
  `password_hash` TEXT NOT NULL,
  `revision` BIGINT NOT NULL DEFAULT 1,
  `totp_enabled` TINYINT(1) NOT NULL DEFAULT 0,
  `totp_secret_enc` TEXT NOT NULL,
  `last_totp_step` BIGINT NOT NULL DEFAULT 0,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_identity_accounts_username` (`unique_scope`, `username_norm`),
  UNIQUE KEY `uq_identity_accounts_email` (`unique_scope`, `email_norm`),
  KEY `idx_identity_accounts_tenant_state` (`tenant_id`, `state`, `created_at`),
  CONSTRAINT `chk_identity_accounts_state` CHECK (`state` IN ('active', 'pending', 'suspended', 'rejected')),
  CONSTRAINT `chk_identity_accounts_rev` CHECK (`revision` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_identity_totp_recovery_codes` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `account_id` VARCHAR(128) NOT NULL,
  `code_hash` VARCHAR(128) NOT NULL,
  `used_at` DATETIME(6) NULL,
  PRIMARY KEY (`tenant_id`, `account_id`, `code_hash`),
  CONSTRAINT `fk_identity_totp_acc` FOREIGN KEY (`tenant_id`, `account_id`)
    REFERENCES `pangolin_identity_accounts` (`tenant_id`, `id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_identity_sessions` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `account_id` VARCHAR(128) NOT NULL,
  `token_hash` VARCHAR(128) NOT NULL,
  `client_ip` VARCHAR(128) NOT NULL DEFAULT '',
  `user_agent` VARCHAR(255) NOT NULL DEFAULT '',
  `revoked` TINYINT(1) NOT NULL DEFAULT 0,
  `expires_at` DATETIME(6) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  `last_seen_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_identity_sessions_token` (`token_hash`),
  KEY `idx_identity_sessions_account` (`tenant_id`, `account_id`, `revoked`),
  CONSTRAINT `fk_identity_sessions_acc` FOREIGN KEY (`tenant_id`, `account_id`)
    REFERENCES `pangolin_identity_accounts` (`tenant_id`, `id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_identity_refresh_tokens` (
  `id` VARCHAR(128) NOT NULL,
  `family_id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `account_id` VARCHAR(128) NOT NULL,
  `session_id` VARCHAR(128) NOT NULL,
  `token_hash` VARCHAR(128) NOT NULL,
  `used_at` DATETIME(6) NULL,
  `revoked` TINYINT(1) NOT NULL DEFAULT 0,
  `expires_at` DATETIME(6) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_identity_refresh_token` (`token_hash`),
  KEY `idx_identity_refresh_family` (`family_id`),
  KEY `idx_identity_refresh_account` (`tenant_id`, `account_id`),
  CONSTRAINT `fk_identity_refresh_sess` FOREIGN KEY (`tenant_id`, `session_id`)
    REFERENCES `pangolin_identity_sessions` (`tenant_id`, `id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_identity_security_events` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `account_id` VARCHAR(128) NOT NULL DEFAULT '',
  `kind` VARCHAR(128) NOT NULL,
  `client_ip` VARCHAR(128) NOT NULL DEFAULT '',
  `details` VARCHAR(512) NOT NULL DEFAULT '',
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_identity_security_events_tenant` (`tenant_id`, `created_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
