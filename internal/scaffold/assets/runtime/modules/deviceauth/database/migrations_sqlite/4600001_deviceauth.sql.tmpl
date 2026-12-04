-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_registrations` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `device_name` TEXT NOT NULL,
  `public_key_b64` TEXT NOT NULL,
  `fingerprint` TEXT NOT NULL,
  `confirm_code` TEXT NOT NULL DEFAULT '',
  `approval_url` TEXT NOT NULL,
  `status` TEXT NOT NULL CHECK (`status` IN ('pending', 'approved', 'rejected')),
  `device_id` TEXT NOT NULL DEFAULT '',
  `expires_at` TEXT NOT NULL,
  `created_at` TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_devices` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `owner_kind` TEXT NOT NULL,
  `owner_id` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `public_key_b64` TEXT NOT NULL,
  `fingerprint` TEXT NOT NULL,
  `revoked` INTEGER NOT NULL DEFAULT 0 CHECK (`revoked` IN (0, 1)),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_deviceauth_devices_owner`
  ON `pangolin_deviceauth_devices` (`tenant_id`, `scope_kind`, `scope_id`, `owner_kind`, `owner_id`);

CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_challenges` (
  `id` TEXT PRIMARY KEY,
  `device_id` TEXT NOT NULL,
  `nonce` TEXT NOT NULL,
  `expires_at` TEXT NOT NULL,
  `used` INTEGER NOT NULL DEFAULT 0 CHECK (`used` IN (0, 1)),
  FOREIGN KEY (`device_id`) REFERENCES `pangolin_deviceauth_devices` (`id`) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS `pangolin_deviceauth_request_nonces` (
  `device_id` TEXT NOT NULL,
  `nonce` TEXT NOT NULL,
  `expires_at` TEXT NOT NULL,
  PRIMARY KEY (`device_id`, `nonce`),
  FOREIGN KEY (`device_id`) REFERENCES `pangolin_deviceauth_devices` (`id`) ON DELETE CASCADE
);
-- +goose Down
SELECT 1;
