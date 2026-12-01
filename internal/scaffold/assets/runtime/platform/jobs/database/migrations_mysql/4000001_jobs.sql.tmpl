-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_jobs_jobs` (
  `id` VARCHAR(160) NOT NULL PRIMARY KEY,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `document` LONGBLOB NOT NULL,
  `fingerprint` VARBINARY(64) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'pending',
  `due_at` DATETIME(6) NOT NULL,
  `deadline` DATETIME(6) NOT NULL,
  `attempts` INT NOT NULL DEFAULT 0,
  `lease_token` VARCHAR(160),
  `locked_by` VARCHAR(160),
  `locked_until` DATETIME(6),
  `cancel_requested` TINYINT(1) NOT NULL DEFAULT 0,
  `last_error` VARCHAR(255),
  `created_at` DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  `finished_at` DATETIME(6),
  CONSTRAINT `chk_jobs_state` CHECK (`state` IN ('pending', 'processing', 'succeeded', 'cancelled', 'dead')),
  CONSTRAINT `fk_jobs_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE INDEX `jobs_due` ON `pangolin_jobs_jobs` (`state`, `due_at`, `id`);
-- +goose Down
SELECT 1;
