-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_aiworkspace_workspaces` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `workspace_id` VARCHAR(128) NOT NULL,
  `template_id` VARCHAR(128) NOT NULL,
  `template_version` VARCHAR(64) NOT NULL,
  `name` VARCHAR(255) NOT NULL,
  `model` VARCHAR(128) NOT NULL,
  `instructions` TEXT NOT NULL,
  `enabled` BOOLEAN NOT NULL DEFAULT TRUE,
  `revision` BIGINT NOT NULL DEFAULT 1,
  `created_by_kind` VARCHAR(32) NOT NULL,
  `created_by_id` VARCHAR(128) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  `disabled_at` DATETIME(6) NULL,
  `disabled_by_kind` VARCHAR(32) NOT NULL DEFAULT '',
  `disabled_by_id` VARCHAR(128) NOT NULL DEFAULT '',
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `workspace_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_aiworkspace_tool_policies` (
  `tenant_id` VARCHAR(128) NOT NULL DEFAULT '',
  `scope_kind` VARCHAR(64) NOT NULL DEFAULT '',
  `scope_id` VARCHAR(128) NOT NULL DEFAULT '',
  `workspace_id` VARCHAR(128) NOT NULL DEFAULT '',
  `tool_name` VARCHAR(191) NOT NULL,
  `enabled` BOOLEAN NULL,
  `requires_approval` BOOLEAN NULL,
  `revision` BIGINT NOT NULL DEFAULT 1,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `workspace_id`, `tool_name`),
  KEY `idx_aiworkspace_tool_policies_lookup` (`tenant_id`, `scope_kind`, `scope_id`, `workspace_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_aiworkspace_mcp_connections` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `connection_id` VARCHAR(128) NOT NULL,
  `workspace_id` VARCHAR(128) NOT NULL DEFAULT '',
  `name` VARCHAR(255) NOT NULL,
  `transport` VARCHAR(32) NOT NULL,
  `endpoint_url` TEXT NOT NULL,
  `command` VARCHAR(512) NOT NULL DEFAULT '',
  `args_json` TEXT NOT NULL,
  `secret_ref` VARCHAR(512) NOT NULL DEFAULT '',
  `enabled` BOOLEAN NOT NULL DEFAULT TRUE,
  `revision` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `connection_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
