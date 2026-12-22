-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_aiworkspace_workspaces` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `workspace_id` TEXT NOT NULL,
  `template_id` TEXT NOT NULL,
  `template_version` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `model` TEXT NOT NULL,
  `instructions` TEXT NOT NULL DEFAULT '',
  `enabled` INTEGER NOT NULL DEFAULT 1,
  `revision` INTEGER NOT NULL DEFAULT 1,
  `created_by_kind` TEXT NOT NULL,
  `created_by_id` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  `disabled_at` TEXT NULL,
  `disabled_by_kind` TEXT NOT NULL DEFAULT '',
  `disabled_by_id` TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `workspace_id`)
);

CREATE TABLE IF NOT EXISTS `pangolin_aiworkspace_tool_policies` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `scope_kind` TEXT NOT NULL DEFAULT '',
  `scope_id` TEXT NOT NULL DEFAULT '',
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `tool_name` TEXT NOT NULL,
  `enabled` INTEGER NULL,
  `requires_approval` INTEGER NULL,
  `revision` INTEGER NOT NULL DEFAULT 1,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `workspace_id`, `tool_name`)
);

CREATE INDEX IF NOT EXISTS `idx_aiworkspace_tool_policies_lookup`
  ON `pangolin_aiworkspace_tool_policies` (`tenant_id`, `scope_kind`, `scope_id`, `workspace_id`);

CREATE TABLE IF NOT EXISTS `pangolin_aiworkspace_mcp_connections` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `connection_id` TEXT NOT NULL,
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `name` TEXT NOT NULL,
  `transport` TEXT NOT NULL,
  `endpoint_url` TEXT NOT NULL DEFAULT '',
  `command` TEXT NOT NULL DEFAULT '',
  `args_json` TEXT NOT NULL DEFAULT '[]',
  `secret_ref` TEXT NOT NULL DEFAULT '',
  `enabled` INTEGER NOT NULL DEFAULT 1,
  `revision` INTEGER NOT NULL DEFAULT 1,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `connection_id`)
);
-- +goose Down
SELECT 1;
