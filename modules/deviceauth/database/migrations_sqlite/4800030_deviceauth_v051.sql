-- +goose Up
ALTER TABLE `pangolin_deviceauth_registrations`
  ADD COLUMN `confirm_code_hash` TEXT NOT NULL DEFAULT '';

ALTER TABLE `pangolin_deviceauth_registrations`
  ADD COLUMN `failed_attempts` INTEGER NOT NULL DEFAULT 0 CHECK (`failed_attempts` >= 0);

CREATE INDEX IF NOT EXISTS `idx_deviceauth_nonces_expires`
  ON `pangolin_deviceauth_request_nonces` (`expires_at`);
-- +goose Down
SELECT 1;
