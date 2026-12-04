-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_blob_objects` (
  `id` VARCHAR(128) NOT NULL,
  `container` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `logical_name` VARCHAR(255) NOT NULL,
  `storage_key` VARCHAR(512) NOT NULL,
  `content_type` VARCHAR(255) NOT NULL,
  `size_bytes` BIGINT NOT NULL,
  `sha256` VARCHAR(64) NOT NULL,
  `state` VARCHAR(32) NOT NULL,
  `expires_at` DATETIME(6) NULL,
  `created_at` DATETIME(6) NOT NULL,
  `committed_at` DATETIME(6) NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_blob_storage_key` (`storage_key`(255)),
  KEY `idx_blob_objects_owner` (`tenant_id`, `container`, `state`),
  KEY `idx_blob_objects_orphans` (`state`, `expires_at`),
  CONSTRAINT `chk_blob_size` CHECK (`size_bytes` >= 0),
  CONSTRAINT `chk_blob_state` CHECK (`state` IN ('staged', 'committed', 'deleting'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
