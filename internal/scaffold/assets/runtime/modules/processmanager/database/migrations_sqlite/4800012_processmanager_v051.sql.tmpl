-- +goose Up
CREATE TABLE `pangolin_processmanager_instances_v051` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `process_type` TEXT NOT NULL,
  `correlation_id` TEXT NOT NULL,
  `state` TEXT NOT NULL,
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `timeout_token` TEXT NOT NULL DEFAULT '',
  `data_json` TEXT NOT NULL DEFAULT '{}',
  `completed` INTEGER NOT NULL DEFAULT 0,
  `failed` INTEGER NOT NULL DEFAULT 0,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  UNIQUE (`tenant_id`, `scope_kind`, `scope_id`, `process_type`, `correlation_id`)
);

INSERT INTO `pangolin_processmanager_instances_v051` (
  `id`, `tenant_id`, `scope_kind`, `scope_id`, `process_type`, `correlation_id`,
  `state`, `version`, `timeout_token`, `data_json`, `completed`, `failed`,
  `created_at`, `updated_at`
)
SELECT
  `id`, `tenant_id`, `scope_kind`, `scope_id`, `process_type`, `correlation_id`,
  `state`, `version`, `timeout_token`, `data_json`, `completed`, `failed`,
  `created_at`, `updated_at`
FROM `pangolin_processmanager_instances`;

DROP TABLE `pangolin_processmanager_instances`;
ALTER TABLE `pangolin_processmanager_instances_v051` RENAME TO `pangolin_processmanager_instances`;

CREATE INDEX IF NOT EXISTS `idx_pm_instances_state`
  ON `pangolin_processmanager_instances` (`tenant_id`, `scope_kind`, `scope_id`, `process_type`, `state`);
-- +goose Down
SELECT 1;
