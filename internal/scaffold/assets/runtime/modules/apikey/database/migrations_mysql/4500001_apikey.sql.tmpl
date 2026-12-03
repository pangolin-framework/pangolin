-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_api_keys` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(191) NOT NULL,
  `prefix` VARCHAR(64) NOT NULL,
  `secret_hash` VARCHAR(128) NOT NULL,
  `prev_secret_hash` VARCHAR(128) NULL,
  `prev_expires_at` DATETIME(6) NULL,
  `creator_kind` VARCHAR(32) NOT NULL,
  `creator_id` VARCHAR(128) NOT NULL,
  `permissions_json` TEXT NOT NULL,
  `expires_at` DATETIME(6) NULL,
  `expiry_notified_at` DATETIME(6) NULL,
  `revoked_at` DATETIME(6) NULL,
  `last_used_at` DATETIME(6) NULL,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `id`),
  UNIQUE KEY `uq_api_keys_secret_hash` (`secret_hash`),
  UNIQUE KEY `uq_api_keys_prev_secret_hash` (`prev_secret_hash`),
  KEY `idx_api_keys_expiring` (`tenant_id`, `scope_kind`, `scope_id`, `expires_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
