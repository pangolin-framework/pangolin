-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_jobs_jobs` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `document` BLOB NOT NULL,
  `fingerprint` BLOB NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'pending' CHECK (`state` IN ('pending', 'processing', 'succeeded', 'cancelled', 'dead')),
  `due_at` TEXT NOT NULL,
  `deadline` TEXT NOT NULL,
  `attempts` INTEGER NOT NULL DEFAULT 0,
  `lease_token` TEXT,
  `locked_by` TEXT,
  `locked_until` TEXT,
  `cancel_requested` INTEGER NOT NULL DEFAULT 0,
  `last_error` TEXT,
  `created_at` TEXT NOT NULL,
  `finished_at` TEXT,
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
);
CREATE INDEX IF NOT EXISTS `jobs_due` ON `pangolin_jobs_jobs` (`state`, `due_at`, `id`);
-- +goose Down
SELECT 1;
