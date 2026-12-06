-- +goose Up
ALTER TABLE `pangolin_identity_accounts`
  ADD COLUMN `pending_totp_secret_enc` TEXT NOT NULL DEFAULT '';

ALTER TABLE `pangolin_identity_sessions`
  ADD COLUMN `account_revision` INTEGER NOT NULL DEFAULT 1 CHECK (`account_revision` >= 1);

ALTER TABLE `pangolin_identity_sessions`
  ADD COLUMN `mfa_verified` INTEGER NOT NULL DEFAULT 0 CHECK (`mfa_verified` IN (0, 1));

ALTER TABLE `pangolin_identity_refresh_tokens`
  ADD COLUMN `account_revision` INTEGER NOT NULL DEFAULT 1 CHECK (`account_revision` >= 1);

CREATE INDEX IF NOT EXISTS `idx_identity_refresh_session`
  ON `pangolin_identity_refresh_tokens` (`tenant_id`, `session_id`);

UPDATE `pangolin_identity_sessions`
SET `account_revision` = COALESCE((
  SELECT a.`revision`
  FROM `pangolin_identity_accounts` a
  WHERE a.`tenant_id` = `pangolin_identity_sessions`.`tenant_id`
    AND a.`id` = `pangolin_identity_sessions`.`account_id`
), 1);

UPDATE `pangolin_identity_refresh_tokens`
SET `account_revision` = COALESCE((
  SELECT a.`revision`
  FROM `pangolin_identity_accounts` a
  WHERE a.`tenant_id` = `pangolin_identity_refresh_tokens`.`tenant_id`
    AND a.`id` = `pangolin_identity_refresh_tokens`.`account_id`
), 1);
-- +goose Down
SELECT 1;
