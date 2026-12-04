-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_objecttags_tags` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(191) NOT NULL,
  `normalized_name` VARCHAR(191) NOT NULL,
  `extra_json` TEXT NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_objecttags_owner_name` (`tenant_id`, `scope_kind`, `scope_id`, `normalized_name`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_objecttags_links` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `object_type` VARCHAR(128) NOT NULL,
  `object_id` VARCHAR(191) NOT NULL,
  `tag_id` VARCHAR(128) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `tag_id`),
  KEY `idx_objecttags_links_reverse` (`tenant_id`, `scope_kind`, `scope_id`, `tag_id`, `object_type`, `object_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
