-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_pubkeyauth_enrollments` (
  `handle` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `public_key_b64` VARCHAR(128) NOT NULL,
  `fingerprint` VARCHAR(128) NOT NULL,
  `hostname` VARCHAR(191) NOT NULL DEFAULT '',
  `label` VARCHAR(191) NOT NULL DEFAULT '',
  `registered_from` VARCHAR(128) NOT NULL DEFAULT '',
  `registered_from_trusted` TINYINT(1) NOT NULL DEFAULT 0,
  `login_url` VARCHAR(512) NOT NULL,
  `status` VARCHAR(32) NOT NULL,
  `confirm_code_hash` VARCHAR(128) NOT NULL DEFAULT '',
  `failed_attempts` INT NOT NULL DEFAULT 0,
  `approved_scope_kind` VARCHAR(64) NOT NULL DEFAULT '',
  `approved_scope_id` VARCHAR(128) NOT NULL DEFAULT '',
  `approved_owner_kind` VARCHAR(32) NOT NULL DEFAULT '',
  `approved_owner_id` VARCHAR(128) NOT NULL DEFAULT '',
  `approved_label` VARCHAR(191) NOT NULL DEFAULT '',
  `key_id` VARCHAR(128) NOT NULL DEFAULT '',
  `expires_at` DATETIME(6) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`handle`),
  CONSTRAINT `chk_pubkeyauth_enroll_status` CHECK (`status` IN ('pending', 'awaiting_confirmation', 'approved', 'rejected')),
  CONSTRAINT `chk_pubkeyauth_enroll_failed` CHECK (`failed_attempts` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `pangolin_pubkeyauth_keys` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `owner_kind` VARCHAR(32) NOT NULL,
  `owner_id` VARCHAR(128) NOT NULL,
  `hostname` VARCHAR(191) NOT NULL DEFAULT '',
  `label` VARCHAR(191) NOT NULL DEFAULT '',
  `public_key_b64` VARCHAR(128) NOT NULL,
  `fingerprint` VARCHAR(128) NOT NULL,
  `registered_from` VARCHAR(128) NOT NULL DEFAULT '',
  `registered_from_trusted` TINYINT(1) NOT NULL DEFAULT 0,
  `revoked` TINYINT(1) NOT NULL DEFAULT 0,
  `last_used_at` DATETIME(6) NULL,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_pubkeyauth_keys_owner` (`tenant_id`, `scope_kind`, `scope_id`, `owner_kind`, `owner_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `pangolin_pubkeyauth_challenges` (
  `key_id` VARCHAR(128) NOT NULL,
  `nonce` VARCHAR(160) NOT NULL,
  `expires_at` DATETIME(6) NOT NULL,
  `used` TINYINT(1) NOT NULL DEFAULT 0,
  PRIMARY KEY (`key_id`, `nonce`),
  KEY `idx_pubkeyauth_challenges_expires` (`expires_at`),
  CONSTRAINT `fk_pubkeyauth_ch_key` FOREIGN KEY (`key_id`)
    REFERENCES `pangolin_pubkeyauth_keys` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
