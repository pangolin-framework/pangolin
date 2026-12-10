-- +goose Up
CREATE TABLE `pangolin_blob_objects_v4920003` (
  `id` TEXT PRIMARY KEY,
  `container` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `logical_name` TEXT NOT NULL,
  `storage_key` TEXT NOT NULL UNIQUE,
  `content_type` TEXT NOT NULL,
  `size_bytes` INTEGER NOT NULL CHECK (`size_bytes` >= 0),
  `sha256` TEXT NOT NULL,
  `state` TEXT NOT NULL CHECK (`state` IN ('uploading', 'staged', 'committed', 'deleting')),
  `expires_at` TEXT NULL,
  `created_at` TEXT NOT NULL,
  `committed_at` TEXT NULL,
  `upload_token` TEXT NOT NULL DEFAULT '',
  `upload_lease_until` TEXT NULL
);

INSERT INTO `pangolin_blob_objects_v4920003` (
  `id`, `container`, `tenant_id`, `scope_kind`, `scope_id`,
  `logical_name`, `storage_key`, `content_type`, `size_bytes`, `sha256`,
  `state`, `expires_at`, `created_at`, `committed_at`,
  `upload_token`, `upload_lease_until`
)
SELECT
  `id`, `container`, `tenant_id`, `scope_kind`, `scope_id`,
  `logical_name`, `storage_key`, `content_type`, `size_bytes`, `sha256`,
  `state`, `expires_at`, `created_at`, `committed_at`,
  '', NULL
FROM `pangolin_blob_objects`;

DROP TABLE `pangolin_blob_objects`;

ALTER TABLE `pangolin_blob_objects_v4920003` RENAME TO `pangolin_blob_objects`;

CREATE INDEX IF NOT EXISTS `idx_blob_objects_owner`
  ON `pangolin_blob_objects` (`tenant_id`, `container`, `state`);

CREATE INDEX IF NOT EXISTS `idx_blob_objects_orphans`
  ON `pangolin_blob_objects` (`state`, `expires_at`);

CREATE INDEX IF NOT EXISTS `idx_blob_objects_upload_lease`
  ON `pangolin_blob_objects` (`state`, `upload_lease_until`);
-- +goose Down
SELECT 1;
