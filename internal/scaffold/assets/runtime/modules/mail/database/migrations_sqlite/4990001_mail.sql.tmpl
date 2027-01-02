-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_mail_deliveries` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `idempotency_key` TEXT NULL,
  `status` TEXT NOT NULL CHECK (`status` IN ('queued', 'sending', 'sent', 'failed')),
  `from_address` TEXT NOT NULL,
  `recipients_json` TEXT NOT NULL,
  `subject` TEXT NOT NULL,
  `attempt_count` INTEGER NOT NULL DEFAULT 0 CHECK (`attempt_count` >= 0),
  `last_error` TEXT NOT NULL DEFAULT '',
  `job_id` TEXT NOT NULL DEFAULT '',
  `created_by` TEXT NOT NULL DEFAULT '',
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  `sent_at` TEXT NULL,
  UNIQUE (`tenant_id`, `scope_kind`, `scope_id`, `idempotency_key`)
);

CREATE INDEX IF NOT EXISTS `idx_mail_deliveries_scope_created`
  ON `pangolin_mail_deliveries` (`tenant_id`, `scope_kind`, `scope_id`, `created_at`, `id`);
-- +goose Down
SELECT 1;
