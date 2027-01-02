-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_mail_deliveries` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `idempotency_key` VARCHAR(160) NULL,
  `status` VARCHAR(32) NOT NULL,
  `from_address` VARCHAR(320) NOT NULL,
  `recipients_json` TEXT NOT NULL,
  `subject` VARCHAR(1000) NOT NULL,
  `attempt_count` INT NOT NULL DEFAULT 0,
  `last_error` VARCHAR(255) NOT NULL DEFAULT '',
  `job_id` VARCHAR(160) NOT NULL DEFAULT '',
  `created_by` VARCHAR(128) NOT NULL DEFAULT '',
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  `sent_at` DATETIME(6) NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_mail_deliveries_idem` (`tenant_id`, `scope_kind`, `scope_id`, `idempotency_key`),
  KEY `idx_mail_deliveries_scope_created` (`tenant_id`, `scope_kind`, `scope_id`, `created_at`, `id`),
  CONSTRAINT `chk_mail_deliveries_status` CHECK (`status` IN ('queued', 'sending', 'sent', 'failed')),
  CONSTRAINT `chk_mail_deliveries_attempts` CHECK (`attempt_count` >= 0),
  CONSTRAINT `chk_mail_deliveries_version` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
