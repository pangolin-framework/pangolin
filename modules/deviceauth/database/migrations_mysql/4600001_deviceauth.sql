-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_registrations` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `device_name` VARCHAR(191) NOT NULL,
  `public_key_b64` VARCHAR(128) NOT NULL,
  `fingerprint` VARCHAR(128) NOT NULL,
  `confirm_code` VARCHAR(32) NOT NULL DEFAULT '',
  `approval_url` VARCHAR(512) NOT NULL,
  `status` VARCHAR(32) NOT NULL,
  `device_id` VARCHAR(128) NOT NULL DEFAULT '',
  `expires_at` DATETIME(6) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `chk_deviceauth_reg_status` CHECK (`status` IN ('pending', 'approved', 'rejected'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_devices` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `owner_kind` VARCHAR(32) NOT NULL,
  `owner_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(191) NOT NULL,
  `public_key_b64` VARCHAR(128) NOT NULL,
  `fingerprint` VARCHAR(128) NOT NULL,
  `revoked` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_deviceauth_devices_owner` (`tenant_id`, `scope_kind`, `scope_id`, `owner_kind`, `owner_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_challenges` (
  `id` VARCHAR(128) NOT NULL,
  `device_id` VARCHAR(128) NOT NULL,
  `nonce` VARCHAR(128) NOT NULL,
  `expires_at` DATETIME(6) NOT NULL,
  `used` TINYINT(1) NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  CONSTRAINT `fk_deviceauth_ch_dev` FOREIGN KEY (`device_id`)
    REFERENCES `pangolin_deviceauth_devices` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_request_nonces` (
  `device_id` VARCHAR(128) NOT NULL,
  `nonce` VARCHAR(128) NOT NULL,
  `expires_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`device_id`, `nonce`),
  CONSTRAINT `fk_deviceauth_nonce_dev` FOREIGN KEY (`device_id`)
    REFERENCES `pangolin_deviceauth_devices` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
