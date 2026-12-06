-- +goose Up
ALTER TABLE `pangolin_workflow_events` ADD COLUMN `scope_kind` TEXT NOT NULL DEFAULT '';
ALTER TABLE `pangolin_workflow_events` ADD COLUMN `scope_id` TEXT NOT NULL DEFAULT '';

ALTER TABLE `pangolin_workflow_subscriptions` ADD COLUMN `scope_kind` TEXT NOT NULL DEFAULT '';
ALTER TABLE `pangolin_workflow_subscriptions` ADD COLUMN `scope_id` TEXT NOT NULL DEFAULT '';

ALTER TABLE `pangolin_workflow_errors` ADD COLUMN `scope_kind` TEXT NOT NULL DEFAULT '';
ALTER TABLE `pangolin_workflow_errors` ADD COLUMN `scope_id` TEXT NOT NULL DEFAULT '';

UPDATE `pangolin_workflow_subscriptions`
SET `scope_kind` = COALESCE((SELECT `scope_kind` FROM `pangolin_workflow_instances` i WHERE i.`tenant_id` = `pangolin_workflow_subscriptions`.`tenant_id` AND i.`id` = `pangolin_workflow_subscriptions`.`instance_id`), ''),
    `scope_id` = COALESCE((SELECT `scope_id` FROM `pangolin_workflow_instances` i WHERE i.`tenant_id` = `pangolin_workflow_subscriptions`.`tenant_id` AND i.`id` = `pangolin_workflow_subscriptions`.`instance_id`), '')
WHERE `scope_kind` = '' AND `scope_id` = '';

UPDATE `pangolin_workflow_errors`
SET `scope_kind` = COALESCE((SELECT `scope_kind` FROM `pangolin_workflow_instances` i WHERE i.`tenant_id` = `pangolin_workflow_errors`.`tenant_id` AND i.`id` = `pangolin_workflow_errors`.`instance_id`), ''),
    `scope_id` = COALESCE((SELECT `scope_id` FROM `pangolin_workflow_instances` i WHERE i.`tenant_id` = `pangolin_workflow_errors`.`tenant_id` AND i.`id` = `pangolin_workflow_errors`.`instance_id`), '')
WHERE `scope_kind` = '' AND `scope_id` = '';

DROP INDEX IF EXISTS `idx_workflow_events_lookup`;
CREATE INDEX `idx_workflow_events_lookup`
  ON `pangolin_workflow_events` (`tenant_id`, `scope_kind`, `scope_id`, `event_name`, `event_key`, `consumed_at`);

DROP INDEX IF EXISTS `idx_workflow_subs_match`;
CREATE INDEX `idx_workflow_subs_match`
  ON `pangolin_workflow_subscriptions` (`tenant_id`, `scope_kind`, `scope_id`, `event_name`, `event_key`);

CREATE UNIQUE INDEX IF NOT EXISTS `uq_wf_sub_owner`
  ON `pangolin_workflow_subscriptions` (`tenant_id`, `scope_kind`, `scope_id`, `instance_id`, `event_name`, `event_key`);

DROP INDEX IF EXISTS `idx_workflow_errors_inst`;
CREATE INDEX `idx_workflow_errors_inst`
  ON `pangolin_workflow_errors` (`tenant_id`, `scope_kind`, `scope_id`, `instance_id`, `occurred_at`);

CREATE INDEX IF NOT EXISTS `idx_workflow_instances_owner`
  ON `pangolin_workflow_instances` (`tenant_id`, `scope_kind`, `scope_id`, `workflow_name`, `status`);
-- +goose Down
SELECT 1;
