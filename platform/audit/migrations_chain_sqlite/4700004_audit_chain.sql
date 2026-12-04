-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_audit_chain_heads` (
  `tenant_id` TEXT PRIMARY KEY,
  `last_seq` INTEGER NOT NULL DEFAULT 0 CHECK (`last_seq` >= 0),
  `last_hash` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS `pangolin_audit_chain_links` (
  `record_id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `seq` INTEGER NOT NULL CHECK (`seq` >= 1),
  `prev_hash` TEXT NOT NULL,
  `entry_hash` TEXT NOT NULL,
  `is_boundary` INTEGER NOT NULL DEFAULT 0,
  `boundary_meta` TEXT NOT NULL DEFAULT '',
  UNIQUE (`tenant_id`, `seq`)
);

CREATE INDEX IF NOT EXISTS `idx_audit_chain_links_tenant_seq`
  ON `pangolin_audit_chain_links` (`tenant_id`, `seq`);

CREATE TABLE IF NOT EXISTS `pangolin_audit_archives` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `first_seq` INTEGER NOT NULL,
  `last_seq` INTEGER NOT NULL,
  `record_count` INTEGER NOT NULL,
  `archive_sha256` TEXT NOT NULL,
  `cutoff_at` TEXT NOT NULL,
  `archived_at` TEXT NOT NULL
);
-- +goose Down
SELECT 1;
