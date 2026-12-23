-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_aiagent_conversations` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `conversation_id` TEXT NOT NULL,
  `revision` INTEGER NOT NULL DEFAULT 1,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `workspace_id`, `conversation_id`)
);

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_messages` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `conversation_id` TEXT NOT NULL,
  `seq` INTEGER NOT NULL,
  `message_json` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `workspace_id`, `conversation_id`, `seq`)
);

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_runs` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `run_id` TEXT NOT NULL,
  `conversation_id` TEXT NOT NULL,
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `provider` TEXT NOT NULL,
  `model` TEXT NOT NULL,
  `auth_revision` TEXT NOT NULL DEFAULT '',
  `policy_version` TEXT NOT NULL DEFAULT '',
  `status` TEXT NOT NULL,
  `step_count` INTEGER NOT NULL DEFAULT 0,
  `tool_call_count` INTEGER NOT NULL DEFAULT 0,
  `usage_json` TEXT NOT NULL DEFAULT '{}',
  `claim_token` TEXT NOT NULL DEFAULT '',
  `final_text` TEXT NOT NULL DEFAULT '',
  `last_error_code` TEXT NOT NULL DEFAULT '',
  `revision` INTEGER NOT NULL DEFAULT 1,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `run_id`)
);

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_tool_calls` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `run_id` TEXT NOT NULL,
  `call_id` TEXT NOT NULL,
  `seq` INTEGER NOT NULL,
  `tool_name` TEXT NOT NULL,
  `arguments_json` TEXT NOT NULL DEFAULT '{}',
  `status` TEXT NOT NULL,
  `approval_id` TEXT NOT NULL DEFAULT '',
  `result_text` TEXT NOT NULL DEFAULT '',
  `is_error` INTEGER NOT NULL DEFAULT 0,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `run_id`, `call_id`)
);

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_provider_contexts` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `conversation_id` TEXT NOT NULL,
  `provider` TEXT NOT NULL,
  `model` TEXT NOT NULL,
  `auth_revision` TEXT NOT NULL,
  `policy_version` TEXT NOT NULL,
  `context_revision` INTEGER NOT NULL DEFAULT 1,
  `opaque_context` BLOB NOT NULL,
  `compacted_at` TEXT NULL,
  `revision` INTEGER NOT NULL DEFAULT 1,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `workspace_id`, `conversation_id`)
);
-- +goose Down
SELECT 1;
