-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_objectversioning_versions` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `object_type` VARCHAR(128) NOT NULL,
  `object_id` VARCHAR(191) NOT NULL,
  `number` BIGINT NOT NULL,
  `content` LONGTEXT NOT NULL,
  `content_hash` VARCHAR(128) NOT NULL,
  `effective_from` DATETIME(6) NULL,
  `restored_from_version_id` VARCHAR(128) NOT NULL DEFAULT '',
  `actor_id` VARCHAR(128) NOT NULL DEFAULT '',
  `note` TEXT NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_objver_versions_num` (`tenant_id`, `object_type`, `object_id`, `number`),
  KEY `idx_objver_versions_asof` (`tenant_id`, `object_type`, `object_id`, `effective_from`),
  CONSTRAINT `chk_objver_num` CHECK (`number` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_objectversioning_labels` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `object_type` VARCHAR(128) NOT NULL,
  `object_id` VARCHAR(191) NOT NULL,
  `label` VARCHAR(128) NOT NULL,
  `version_id` VARCHAR(128) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `object_type`, `object_id`, `label`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_objectversioning_pins` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `version_id` VARCHAR(128) NOT NULL,
  `holder` VARCHAR(191) NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `version_id`, `holder`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
