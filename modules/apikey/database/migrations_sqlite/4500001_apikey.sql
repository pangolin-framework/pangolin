-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_api_keys` (
  `id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `prefix` TEXT NOT NULL,
  `secret_hash` TEXT NOT NULL UNIQUE,
  `prev_secret_hash` TEXT NULL UNIQUE,
  `prev_expires_at` TEXT NULL,
  `creator_kind` TEXT NOT NULL,
  `creator_id` TEXT NOT NULL,
  `permissions_json` TEXT NOT NULL,
  `expires_at` TEXT NULL,
  `expiry_notified_at` TEXT NULL,
  `revoked_at` TEXT NULL,
  `last_used_at` TEXT NULL,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `id`)
);

CREATE INDEX IF NOT EXISTS `idx_api_keys_expiring`
  ON `pangolin_security_api_keys` (`tenant_id`, `scope_kind`, `scope_id`, `expires_at`);
-- +goose Down
SELECT 1;
