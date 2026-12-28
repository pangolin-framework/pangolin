-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_identity_webauthn_credentials` (
  `tenant_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `account_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `credential_id` VARCHAR(1400) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `public_key_cose` BLOB NOT NULL,
  `algorithm` INT NOT NULL,
  `aaguid` VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  `name` VARCHAR(128) NOT NULL DEFAULT '',
  `sign_count` BIGINT NOT NULL DEFAULT 0,
  `backup_eligible` TINYINT(1) NOT NULL DEFAULT 0,
  `backup_state` TINYINT(1) NOT NULL DEFAULT 0,
  `frozen` TINYINT(1) NOT NULL DEFAULT 0,
  `frozen_reason` VARCHAR(128) NOT NULL DEFAULT '',
  `transports_json` TEXT NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  `last_used_at` DATETIME(6) NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_identity_webauthn_cid` (`tenant_id`, `credential_id`),
  KEY `idx_identity_webauthn_account` (`tenant_id`, `account_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
