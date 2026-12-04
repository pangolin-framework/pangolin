-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_workflow_instances` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `workflow_name` TEXT NOT NULL,
  `status` TEXT NOT NULL,
  `current_step` TEXT NOT NULL DEFAULT '',
  `state_json` TEXT NOT NULL DEFAULT '{}',
  `state_format` TEXT NOT NULL DEFAULT 'pangolin/v1',
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `wait_event_name` TEXT NOT NULL DEFAULT '',
  `wait_event_key` TEXT NOT NULL DEFAULT '',
  `next_wake_at` TEXT NULL,
  `retry_count` INTEGER NOT NULL DEFAULT 0 CHECK (`retry_count` >= 0),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  `completed_at` TEXT NULL
);

CREATE INDEX IF NOT EXISTS `idx_workflow_instances_due`
  ON `pangolin_workflow_instances` (`status`, `next_wake_at`);

CREATE INDEX IF NOT EXISTS `idx_workflow_instances_tenant`
  ON `pangolin_workflow_instances` (`tenant_id`, `workflow_name`, `status`);

CREATE TABLE IF NOT EXISTS `pangolin_workflow_events` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `event_name` TEXT NOT NULL,
  `event_key` TEXT NOT NULL,
  `payload_json` TEXT NOT NULL DEFAULT '{}',
  `published_at` TEXT NOT NULL,
  `consumed_at` TEXT NULL
);

CREATE INDEX IF NOT EXISTS `idx_workflow_events_lookup`
  ON `pangolin_workflow_events` (`tenant_id`, `event_name`, `event_key`, `consumed_at`);

CREATE TABLE IF NOT EXISTS `pangolin_workflow_subscriptions` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `instance_id` TEXT NOT NULL,
  `event_name` TEXT NOT NULL,
  `event_key` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  UNIQUE (`tenant_id`, `instance_id`, `event_name`, `event_key`)
);

CREATE INDEX IF NOT EXISTS `idx_workflow_subs_match`
  ON `pangolin_workflow_subscriptions` (`tenant_id`, `event_name`, `event_key`);

CREATE TABLE IF NOT EXISTS `pangolin_workflow_errors` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `instance_id` TEXT NOT NULL,
  `step_name` TEXT NOT NULL,
  `message` TEXT NOT NULL,
  `attempt` INTEGER NOT NULL CHECK (`attempt` >= 1),
  `occurred_at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_workflow_errors_inst`
  ON `pangolin_workflow_errors` (`tenant_id`, `instance_id`, `occurred_at`);
-- +goose Down
SELECT 1;
