-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_aiagent_conversations` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `workspace_id` VARCHAR(128) NOT NULL DEFAULT '',
  `conversation_id` VARCHAR(128) NOT NULL,
  `revision` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `workspace_id`, `conversation_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_messages` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `workspace_id` VARCHAR(128) NOT NULL DEFAULT '',
  `conversation_id` VARCHAR(128) NOT NULL,
  `seq` BIGINT NOT NULL,
  `message_json` LONGTEXT NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `workspace_id`, `conversation_id`, `seq`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_runs` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `run_id` VARCHAR(128) NOT NULL,
  `conversation_id` VARCHAR(128) NOT NULL,
  `workspace_id` VARCHAR(128) NOT NULL DEFAULT '',
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `provider` VARCHAR(64) NOT NULL,
  `model` VARCHAR(128) NOT NULL,
  `auth_revision` VARCHAR(128) NOT NULL DEFAULT '',
  `policy_version` VARCHAR(128) NOT NULL DEFAULT '',
  `status` VARCHAR(48) NOT NULL,
  `step_count` INT NOT NULL DEFAULT 0,
  `tool_call_count` INT NOT NULL DEFAULT 0,
  `usage_json` TEXT NOT NULL,
  `claim_token` VARCHAR(128) NOT NULL DEFAULT '',
  `final_text` LONGTEXT NOT NULL,
  `last_error_code` VARCHAR(128) NOT NULL DEFAULT '',
  `revision` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `run_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_tool_calls` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `run_id` VARCHAR(128) NOT NULL,
  `call_id` VARCHAR(128) NOT NULL,
  `seq` INT NOT NULL,
  `tool_name` VARCHAR(191) NOT NULL,
  `arguments_json` LONGTEXT NOT NULL,
  `status` VARCHAR(32) NOT NULL,
  `approval_id` VARCHAR(128) NOT NULL DEFAULT '',
  `result_text` LONGTEXT NOT NULL,
  `is_error` TINYINT(1) NOT NULL DEFAULT 0,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `run_id`, `call_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_aiagent_provider_contexts` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `workspace_id` VARCHAR(128) NOT NULL DEFAULT '',
  `conversation_id` VARCHAR(128) NOT NULL,
  `provider` VARCHAR(64) NOT NULL,
  `model` VARCHAR(128) NOT NULL,
  `auth_revision` VARCHAR(128) NOT NULL,
  `policy_version` VARCHAR(128) NOT NULL,
  `context_revision` BIGINT NOT NULL DEFAULT 1,
  `opaque_context` LONGBLOB NOT NULL,
  `compacted_at` DATETIME(6) NULL,
  `revision` BIGINT NOT NULL DEFAULT 1,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `workspace_id`, `conversation_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
