-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_keyring_keys` (
  `purpose` TEXT NOT NULL,
  `key_id` TEXT NOT NULL,
  `algorithm` TEXT NOT NULL CHECK (`algorithm` IN ('AES-256-GCM', 'HS256', 'EdDSA', 'ES256', 'RS256')),
  `state` TEXT NOT NULL CHECK (`state` IN ('active', 'retiring', 'revoked')),
  `active_purpose` TEXT NULL UNIQUE,
  `wrapped` INTEGER NOT NULL DEFAULT 0 CHECK (`wrapped` IN (0, 1)),
  `material_data` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  `expires_at` TEXT NULL,
  PRIMARY KEY (`purpose`, `key_id`),
  CONSTRAINT `chk_keyring_active_purpose` CHECK (
    (`state` = 'active' AND `active_purpose` = `purpose`) OR
    (`state` <> 'active' AND `active_purpose` IS NULL)
  )
);
CREATE INDEX IF NOT EXISTS `idx_keyring_keys_purpose_created`
  ON `pangolin_security_keyring_keys` (`purpose`, `created_at` DESC);
-- +goose Down
SELECT 1;
