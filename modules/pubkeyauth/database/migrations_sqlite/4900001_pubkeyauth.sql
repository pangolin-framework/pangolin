-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_pubkeyauth_enrollments` (
  `handle` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `public_key_b64` TEXT NOT NULL,
  `fingerprint` TEXT NOT NULL,
  `hostname` TEXT NOT NULL DEFAULT '',
  `label` TEXT NOT NULL DEFAULT '',
  `registered_from` TEXT NOT NULL DEFAULT '',
  `registered_from_trusted` INTEGER NOT NULL DEFAULT 0 CHECK (`registered_from_trusted` IN (0, 1)),
  `login_url` TEXT NOT NULL,
  `status` TEXT NOT NULL CHECK (`status` IN ('pending', 'awaiting_confirmation', 'approved', 'rejected')),
  `confirm_code_hash` TEXT NOT NULL DEFAULT '',
  `failed_attempts` INTEGER NOT NULL DEFAULT 0 CHECK (`failed_attempts` >= 0),
  `approved_scope_kind` TEXT NOT NULL DEFAULT '',
  `approved_scope_id` TEXT NOT NULL DEFAULT '',
  `approved_owner_kind` TEXT NOT NULL DEFAULT '',
  `approved_owner_id` TEXT NOT NULL DEFAULT '',
  `approved_label` TEXT NOT NULL DEFAULT '',
  `key_id` TEXT NOT NULL DEFAULT '',
  `expires_at` TEXT NOT NULL,
  `created_at` TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS `pangolin_pubkeyauth_keys` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `owner_kind` TEXT NOT NULL,
  `owner_id` TEXT NOT NULL,
  `hostname` TEXT NOT NULL DEFAULT '',
  `label` TEXT NOT NULL DEFAULT '',
  `public_key_b64` TEXT NOT NULL,
  `fingerprint` TEXT NOT NULL,
  `registered_from` TEXT NOT NULL DEFAULT '',
  `registered_from_trusted` INTEGER NOT NULL DEFAULT 0 CHECK (`registered_from_trusted` IN (0, 1)),
  `revoked` INTEGER NOT NULL DEFAULT 0 CHECK (`revoked` IN (0, 1)),
  `last_used_at` TEXT NULL,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_pubkeyauth_keys_owner`
  ON `pangolin_pubkeyauth_keys` (`tenant_id`, `scope_kind`, `scope_id`, `owner_kind`, `owner_id`);

CREATE TABLE IF NOT EXISTS `pangolin_pubkeyauth_challenges` (
  `key_id` TEXT NOT NULL,
  `nonce` TEXT NOT NULL,
  `expires_at` TEXT NOT NULL,
  `used` INTEGER NOT NULL DEFAULT 0 CHECK (`used` IN (0, 1)),
  PRIMARY KEY (`key_id`, `nonce`),
  FOREIGN KEY (`key_id`) REFERENCES `pangolin_pubkeyauth_keys` (`id`) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS `idx_pubkeyauth_challenges_expires`
  ON `pangolin_pubkeyauth_challenges` (`expires_at`);
-- +goose Down
SELECT 1;
