-- +goose Up
ALTER TABLE `pangolin_webhook_deliveries`
  ADD COLUMN `scope_kind` VARCHAR(64) NOT NULL DEFAULT '' AFTER `tenant_id`,
  ADD COLUMN `scope_id` VARCHAR(128) NOT NULL DEFAULT '' AFTER `scope_kind`,
  ADD COLUMN `lease_token` VARCHAR(128) NOT NULL DEFAULT '' AFTER `next_attempt_at`,
  ADD COLUMN `lease_until` DATETIME(6) NULL AFTER `lease_token`;

ALTER TABLE `pangolin_webhook_subscriptions`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_webhook_deliveries`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

UPDATE `pangolin_webhook_deliveries` d
JOIN `pangolin_webhook_subscriptions` s
  ON s.`id` = d.`subscription_id` AND s.`tenant_id` = d.`tenant_id`
SET d.`scope_kind` = s.`scope_kind`, d.`scope_id` = s.`scope_id`
WHERE d.`scope_kind` = '' AND d.`scope_id` = '';

ALTER TABLE `pangolin_webhook_subscriptions`
  ADD KEY `idx_webhook_subs_owner` (`tenant_id`, `scope_kind`, `scope_id`, `active`);

ALTER TABLE `pangolin_webhook_deliveries`
  DROP INDEX `idx_webhook_del_due`,
  ADD KEY `idx_webhook_del_due` (`status`, `next_attempt_at`, `lease_until`),
  ADD KEY `idx_webhook_del_owner` (`tenant_id`, `scope_kind`, `scope_id`, `subscription_id`, `created_at`);
-- +goose Down
SELECT 1;
