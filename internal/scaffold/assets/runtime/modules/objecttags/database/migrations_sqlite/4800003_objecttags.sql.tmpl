-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_objecttags_tags` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `normalized_name` TEXT NOT NULL,
  `extra_json` TEXT NOT NULL DEFAULT '{}',
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  UNIQUE (`tenant_id`, `scope_kind`, `scope_id`, `normalized_name`)
);

CREATE TABLE IF NOT EXISTS `pangolin_objecttags_links` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `object_type` TEXT NOT NULL,
  `object_id` TEXT NOT NULL,
  `tag_id` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `tag_id`)
);

CREATE INDEX IF NOT EXISTS `idx_objecttags_links_reverse`
  ON `pangolin_objecttags_links` (`tenant_id`, `scope_kind`, `scope_id`, `tag_id`, `object_type`, `object_id`);
-- +goose Down
SELECT 1;
