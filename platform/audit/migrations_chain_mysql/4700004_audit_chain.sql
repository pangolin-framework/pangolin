-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_audit_chain_heads` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `last_seq` BIGINT NOT NULL DEFAULT 0,
  `last_hash` VARCHAR(128) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`),
  CONSTRAINT `chk_audit_head_seq` CHECK (`last_seq` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_audit_chain_links` (
  `record_id` VARCHAR(160) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `seq` BIGINT NOT NULL,
  `prev_hash` VARCHAR(128) NOT NULL,
  `entry_hash` VARCHAR(128) NOT NULL,
  `is_boundary` TINYINT(1) NOT NULL DEFAULT 0,
  `boundary_meta` TEXT NOT NULL,
  PRIMARY KEY (`record_id`),
  UNIQUE KEY `uq_audit_chain_tenant_seq` (`tenant_id`, `seq`),
  CONSTRAINT `chk_audit_link_seq` CHECK (`seq` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_audit_archives` (
  `id` VARCHAR(160) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `first_seq` BIGINT NOT NULL,
  `last_seq` BIGINT NOT NULL,
  `record_count` BIGINT NOT NULL,
  `archive_sha256` VARCHAR(128) NOT NULL,
  `cutoff_at` DATETIME(6) NOT NULL,
  `archived_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
