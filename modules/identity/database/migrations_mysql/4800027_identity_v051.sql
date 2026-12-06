-- +goose Up
ALTER TABLE `pangolin_identity_refresh_tokens`
  DROP FOREIGN KEY `fk_identity_refresh_sess`;

ALTER TABLE `pangolin_identity_sessions`
  DROP FOREIGN KEY `fk_identity_sessions_acc`;

ALTER TABLE `pangolin_identity_totp_recovery_codes`
  DROP FOREIGN KEY `fk_identity_totp_acc`;

ALTER TABLE `pangolin_identity_accounts`
  ADD COLUMN `pending_totp_secret_enc` TEXT NULL AFTER `totp_secret_enc`;

UPDATE `pangolin_identity_accounts`
SET `pending_totp_secret_enc` = ''
WHERE `pending_totp_secret_enc` IS NULL;

ALTER TABLE `pangolin_identity_accounts`
  MODIFY COLUMN `pending_totp_secret_enc` TEXT NOT NULL,
  MODIFY COLUMN `username` VARCHAR(255) NOT NULL,
  MODIFY COLUMN `username_norm` VARCHAR(255) NOT NULL,
  MODIFY COLUMN `email` VARCHAR(255) NOT NULL,
  MODIFY COLUMN `email_norm` VARCHAR(255) NOT NULL;

ALTER TABLE `pangolin_identity_sessions`
  ADD COLUMN `account_revision` BIGINT NOT NULL DEFAULT 1 AFTER `account_id`,
  ADD COLUMN `mfa_verified` TINYINT(1) NOT NULL DEFAULT 0 AFTER `revoked`,
  MODIFY COLUMN `user_agent` TEXT NOT NULL,
  ADD CONSTRAINT `chk_identity_sessions_rev` CHECK (`account_revision` >= 1);

ALTER TABLE `pangolin_identity_refresh_tokens`
  ADD COLUMN `account_revision` BIGINT NOT NULL DEFAULT 1 AFTER `session_id`,
  ADD KEY `idx_identity_refresh_session` (`tenant_id`, `session_id`),
  ADD CONSTRAINT `chk_identity_refresh_rev` CHECK (`account_revision` >= 1);

ALTER TABLE `pangolin_identity_security_events`
  MODIFY COLUMN `details` TEXT NOT NULL;

ALTER TABLE `pangolin_identity_accounts`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_identity_totp_recovery_codes`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_identity_sessions`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_identity_refresh_tokens`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_identity_security_events`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

ALTER TABLE `pangolin_identity_totp_recovery_codes`
  ADD CONSTRAINT `fk_identity_totp_acc` FOREIGN KEY (`tenant_id`, `account_id`)
    REFERENCES `pangolin_identity_accounts` (`tenant_id`, `id`) ON DELETE CASCADE;

ALTER TABLE `pangolin_identity_sessions`
  ADD CONSTRAINT `fk_identity_sessions_acc` FOREIGN KEY (`tenant_id`, `account_id`)
    REFERENCES `pangolin_identity_accounts` (`tenant_id`, `id`) ON DELETE CASCADE;

ALTER TABLE `pangolin_identity_refresh_tokens`
  ADD CONSTRAINT `fk_identity_refresh_sess` FOREIGN KEY (`tenant_id`, `session_id`)
    REFERENCES `pangolin_identity_sessions` (`tenant_id`, `id`) ON DELETE CASCADE;

UPDATE `pangolin_identity_sessions` s
JOIN `pangolin_identity_accounts` a
  ON a.`tenant_id` = s.`tenant_id` AND a.`id` = s.`account_id`
SET s.`account_revision` = a.`revision`;

UPDATE `pangolin_identity_refresh_tokens` r
JOIN `pangolin_identity_accounts` a
  ON a.`tenant_id` = r.`tenant_id` AND a.`id` = r.`account_id`
SET r.`account_revision` = a.`revision`;
-- +goose Down
SELECT 1;
