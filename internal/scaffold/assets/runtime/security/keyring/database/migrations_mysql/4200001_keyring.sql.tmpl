-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_keyring_keys` (
  `purpose` VARCHAR(128) NOT NULL,
  `key_id` VARCHAR(128) NOT NULL,
  `algorithm` VARCHAR(32) NOT NULL,
  `state` VARCHAR(32) NOT NULL,
  `active_purpose` VARCHAR(128) NULL,
  `wrapped` TINYINT(1) NOT NULL DEFAULT 0,
  `material_data` TEXT NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  `expires_at` DATETIME(6) NULL,
  PRIMARY KEY (`purpose`, `key_id`),
  UNIQUE KEY `uq_keyring_active_purpose` (`active_purpose`),
  KEY `idx_keyring_keys_purpose_created` (`purpose`, `created_at`),
  CONSTRAINT `chk_keyring_alg` CHECK (`algorithm` IN ('AES-256-GCM', 'HS256', 'EdDSA', 'ES256', 'RS256')),
  CONSTRAINT `chk_keyring_state` CHECK (`state` IN ('active', 'retiring', 'revoked')),
  CONSTRAINT `chk_keyring_active_purpose` CHECK (
    (`state` = 'active' AND `active_purpose` = `purpose`) OR
    (`state` <> 'active' AND `active_purpose` IS NULL)
  )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
