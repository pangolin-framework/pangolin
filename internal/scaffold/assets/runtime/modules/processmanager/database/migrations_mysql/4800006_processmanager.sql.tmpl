-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_processmanager_instances` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `process_type` VARCHAR(128) NOT NULL,
  `correlation_id` VARCHAR(191) NOT NULL,
  `state` VARCHAR(128) NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 1,
  `timeout_token` VARCHAR(128) NOT NULL DEFAULT '',
  `data_json` LONGTEXT NOT NULL,
  `completed` TINYINT(1) NOT NULL DEFAULT 0,
  `failed` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_pm_tenant_type_corr` (`tenant_id`, `process_type`, `correlation_id`),
  KEY `idx_pm_instances_state` (`tenant_id`, `process_type`, `state`),
  CONSTRAINT `chk_pm_version` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
