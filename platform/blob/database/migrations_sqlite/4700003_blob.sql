-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_blob_objects` (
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
  `state` TEXT NOT NULL CHECK (`state` IN ('staged', 'committed', 'deleting')),
  `expires_at` TEXT NULL,
  `created_at` TEXT NOT NULL,
  `committed_at` TEXT NULL
);

CREATE INDEX IF NOT EXISTS `idx_blob_objects_owner`
  ON `pangolin_blob_objects` (`tenant_id`, `container`, `state`);

CREATE INDEX IF NOT EXISTS `idx_blob_objects_orphans`
  ON `pangolin_blob_objects` (`state`, `expires_at`);
-- +goose Down
SELECT 1;
