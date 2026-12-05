-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_workflow_instances` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `workflow_name` VARCHAR(128) NOT NULL,
  `status` VARCHAR(32) NOT NULL,
  `current_step` VARCHAR(128) NOT NULL DEFAULT '',
  `state_json` LONGTEXT NOT NULL,
  `state_format` VARCHAR(64) NOT NULL DEFAULT 'pangolin/v1',
  `version` BIGINT NOT NULL DEFAULT 1,
  `wait_event_name` VARCHAR(128) NOT NULL DEFAULT '',
  `wait_event_key` VARCHAR(191) NOT NULL DEFAULT '',
  `next_wake_at` DATETIME(6) NULL,
  `retry_count` INT NOT NULL DEFAULT 0,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  `completed_at` DATETIME(6) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_workflow_instances_due` (`status`, `next_wake_at`),
  KEY `idx_workflow_instances_tenant` (`tenant_id`, `workflow_name`, `status`),
  CONSTRAINT `chk_wf_version` CHECK (`version` >= 1),
  CONSTRAINT `chk_wf_retry` CHECK (`retry_count` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_workflow_events` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `event_name` VARCHAR(128) NOT NULL,
  `event_key` VARCHAR(191) NOT NULL,
  `payload_json` LONGTEXT NOT NULL,
  `published_at` DATETIME(6) NOT NULL,
  `consumed_at` DATETIME(6) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_workflow_events_lookup` (`tenant_id`, `event_name`, `event_key`, `consumed_at`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_workflow_subscriptions` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `instance_id` VARCHAR(128) NOT NULL,
  `event_name` VARCHAR(128) NOT NULL,
  `event_key` VARCHAR(191) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_wf_sub` (`tenant_id`, `instance_id`, `event_name`, `event_key`),
  KEY `idx_workflow_subs_match` (`tenant_id`, `event_name`, `event_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_workflow_errors` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `instance_id` VARCHAR(128) NOT NULL,
  `step_name` VARCHAR(128) NOT NULL,
  `message` TEXT NOT NULL,
  `attempt` INT NOT NULL,
  `occurred_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_workflow_errors_inst` (`tenant_id`, `instance_id`, `occurred_at`),
  CONSTRAINT `chk_wf_attempt` CHECK (`attempt` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
