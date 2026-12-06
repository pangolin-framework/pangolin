-- +goose Up
ALTER TABLE `pangolin_webhook_deliveries` ADD COLUMN `scope_kind` TEXT NOT NULL DEFAULT '';
ALTER TABLE `pangolin_webhook_deliveries` ADD COLUMN `scope_id` TEXT NOT NULL DEFAULT '';
ALTER TABLE `pangolin_webhook_deliveries` ADD COLUMN `lease_token` TEXT NOT NULL DEFAULT '';
ALTER TABLE `pangolin_webhook_deliveries` ADD COLUMN `lease_until` TEXT NULL;

UPDATE `pangolin_webhook_deliveries`
SET `scope_kind` = COALESCE((SELECT `scope_kind` FROM `pangolin_webhook_subscriptions` s WHERE s.`id` = `pangolin_webhook_deliveries`.`subscription_id` AND s.`tenant_id` = `pangolin_webhook_deliveries`.`tenant_id`), ''),
    `scope_id` = COALESCE((SELECT `scope_id` FROM `pangolin_webhook_subscriptions` s WHERE s.`id` = `pangolin_webhook_deliveries`.`subscription_id` AND s.`tenant_id` = `pangolin_webhook_deliveries`.`tenant_id`), '')
WHERE `scope_kind` = '' AND `scope_id` = '';

CREATE INDEX IF NOT EXISTS `idx_webhook_subs_owner`
  ON `pangolin_webhook_subscriptions` (`tenant_id`, `scope_kind`, `scope_id`, `active`);

DROP INDEX IF EXISTS `idx_webhook_del_due`;
CREATE INDEX `idx_webhook_del_due`
  ON `pangolin_webhook_deliveries` (`status`, `next_attempt_at`, `lease_until`);

CREATE INDEX IF NOT EXISTS `idx_webhook_del_owner`
  ON `pangolin_webhook_deliveries` (`tenant_id`, `scope_kind`, `scope_id`, `subscription_id`, `created_at`);
-- +goose Down
SELECT 1;
