-- +goose Up
ALTER TABLE `pangolin_workflow_events`
  ADD COLUMN `scope_kind` VARCHAR(64) NOT NULL DEFAULT '' AFTER `tenant_id`,
  ADD COLUMN `scope_id` VARCHAR(128) NOT NULL DEFAULT '' AFTER `scope_kind`;

ALTER TABLE `pangolin_workflow_subscriptions`
  ADD COLUMN `scope_kind` VARCHAR(64) NOT NULL DEFAULT '' AFTER `tenant_id`,
  ADD COLUMN `scope_id` VARCHAR(128) NOT NULL DEFAULT '' AFTER `scope_kind`;

ALTER TABLE `pangolin_workflow_errors`
  ADD COLUMN `scope_kind` VARCHAR(64) NOT NULL DEFAULT '' AFTER `tenant_id`,
  ADD COLUMN `scope_id` VARCHAR(128) NOT NULL DEFAULT '' AFTER `scope_kind`;

ALTER TABLE `pangolin_workflow_instances`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_workflow_events`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_workflow_subscriptions`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_workflow_errors`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

UPDATE `pangolin_workflow_subscriptions` s
JOIN `pangolin_workflow_instances` i
  ON i.`tenant_id` = s.`tenant_id` AND i.`id` = s.`instance_id`
SET s.`scope_kind` = i.`scope_kind`, s.`scope_id` = i.`scope_id`
WHERE s.`scope_kind` = '' AND s.`scope_id` = '';

UPDATE `pangolin_workflow_errors` e
JOIN `pangolin_workflow_instances` i
  ON i.`tenant_id` = e.`tenant_id` AND i.`id` = e.`instance_id`
SET e.`scope_kind` = i.`scope_kind`, e.`scope_id` = i.`scope_id`
WHERE e.`scope_kind` = '' AND e.`scope_id` = '';

ALTER TABLE `pangolin_workflow_events`
  DROP INDEX `idx_workflow_events_lookup`,
  ADD KEY `idx_workflow_events_lookup` (`tenant_id`, `scope_kind`, `scope_id`, `event_name`, `event_key`, `consumed_at`);

ALTER TABLE `pangolin_workflow_subscriptions`
  DROP INDEX `uq_wf_sub`,
  DROP INDEX `idx_workflow_subs_match`,
  ADD UNIQUE KEY `uq_wf_sub` (`tenant_id`, `scope_kind`, `scope_id`, `instance_id`, `event_name`, `event_key`),
  ADD KEY `idx_workflow_subs_match` (`tenant_id`, `scope_kind`, `scope_id`, `event_name`, `event_key`);

ALTER TABLE `pangolin_workflow_errors`
  DROP INDEX `idx_workflow_errors_inst`,
  ADD KEY `idx_workflow_errors_inst` (`tenant_id`, `scope_kind`, `scope_id`, `instance_id`, `occurred_at`);

ALTER TABLE `pangolin_workflow_instances`
  ADD KEY `idx_workflow_instances_owner` (`tenant_id`, `scope_kind`, `scope_id`, `workflow_name`, `status`);
-- +goose Down
SELECT 1;
