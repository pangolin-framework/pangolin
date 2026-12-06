-- +goose Up
ALTER TABLE `pangolin_deviceauth_challenges`
  DROP FOREIGN KEY `fk_deviceauth_ch_dev`;

ALTER TABLE `pangolin_deviceauth_request_nonces`
  DROP FOREIGN KEY `fk_deviceauth_nonce_dev`;

ALTER TABLE `pangolin_deviceauth_registrations`
  ADD COLUMN `confirm_code_hash` VARCHAR(128) NOT NULL DEFAULT '' AFTER `confirm_code`,
  ADD COLUMN `failed_attempts` INT NOT NULL DEFAULT 0 AFTER `confirm_code_hash`,
  ADD CONSTRAINT `chk_deviceauth_reg_attempts` CHECK (`failed_attempts` >= 0);

ALTER TABLE `pangolin_deviceauth_request_nonces`
  ADD KEY `idx_deviceauth_nonces_expires` (`expires_at`);

ALTER TABLE `pangolin_deviceauth_registrations`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_deviceauth_devices`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_deviceauth_challenges`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_deviceauth_request_nonces`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

ALTER TABLE `pangolin_deviceauth_challenges`
  ADD CONSTRAINT `fk_deviceauth_ch_dev` FOREIGN KEY (`device_id`)
    REFERENCES `pangolin_deviceauth_devices` (`id`) ON DELETE CASCADE;

ALTER TABLE `pangolin_deviceauth_request_nonces`
  ADD CONSTRAINT `fk_deviceauth_nonce_dev` FOREIGN KEY (`device_id`)
    REFERENCES `pangolin_deviceauth_devices` (`id`) ON DELETE CASCADE;
-- +goose Down
SELECT 1;
