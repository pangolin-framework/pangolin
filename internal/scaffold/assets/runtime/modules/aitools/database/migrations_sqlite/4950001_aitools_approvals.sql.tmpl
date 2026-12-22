-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_aitools_approvals` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `approval_id` TEXT NOT NULL,
  `parent_approval_id` TEXT NOT NULL DEFAULT '',
  `initiator_kind` TEXT NOT NULL,
  `initiator_id` TEXT NOT NULL,
  `actor_kind` TEXT NOT NULL DEFAULT '',
  `actor_id` TEXT NOT NULL DEFAULT '',
  `auth_source_json` TEXT NOT NULL DEFAULT '{}',
  `workspace_id` TEXT NOT NULL DEFAULT '',
  `run_id` TEXT NOT NULL DEFAULT '',
  `call_id` TEXT NOT NULL DEFAULT '',
  `tool_source` TEXT NOT NULL,
  `tool_name` TEXT NOT NULL,
  `tool_version` TEXT NOT NULL,
  `schema_hash` TEXT NOT NULL,
  `args_digest` TEXT NOT NULL,
  `encrypted_args` BLOB NOT NULL,
  `idempotency_op` TEXT NOT NULL DEFAULT '',
  `idempotency_key` TEXT NOT NULL DEFAULT '',
  `status` TEXT NOT NULL,
  `expires_at` TEXT NULL,
  `decided_by_kind` TEXT NOT NULL DEFAULT '',
  `decided_by_id` TEXT NOT NULL DEFAULT '',
  `decided_at` TEXT NULL,
  `decision_reason` TEXT NOT NULL DEFAULT '',
  `claim_token` TEXT NOT NULL DEFAULT '',
  `revision` INTEGER NOT NULL DEFAULT 1,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `approval_id`)
);

CREATE INDEX IF NOT EXISTS `idx_aitools_approvals_status_exp`
  ON `pangolin_aitools_approvals` (`tenant_id`, `scope_kind`, `scope_id`, `status`, `expires_at`);

CREATE INDEX IF NOT EXISTS `idx_aitools_approvals_run`
  ON `pangolin_aitools_approvals` (`tenant_id`, `scope_kind`, `scope_id`, `run_id`);
-- +goose Down
SELECT 1;
