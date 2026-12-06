-- +goose Up
CREATE TABLE `pangolin_objectversioning_versions_v051` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `object_type` TEXT NOT NULL,
  `object_id` TEXT NOT NULL,
  `number` INTEGER NOT NULL CHECK (`number` >= 1),
  `content` TEXT NOT NULL,
  `content_hash` TEXT NOT NULL,
  `effective_from` TEXT NULL,
  `restored_from_version_id` TEXT NOT NULL DEFAULT '',
  `actor_id` TEXT NOT NULL DEFAULT '',
  `note` TEXT NOT NULL DEFAULT '',
  `created_at` TEXT NOT NULL,
  UNIQUE (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `number`)
);

INSERT INTO `pangolin_objectversioning_versions_v051`
  (`id`, `tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `number`, `content`, `content_hash`, `effective_from`, `restored_from_version_id`, `actor_id`, `note`, `created_at`)
SELECT `id`, `tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `number`, `content`, `content_hash`, `effective_from`, `restored_from_version_id`, `actor_id`, `note`, `created_at`
FROM `pangolin_objectversioning_versions`;

DROP TABLE `pangolin_objectversioning_versions`;
ALTER TABLE `pangolin_objectversioning_versions_v051` RENAME TO `pangolin_objectversioning_versions`;

CREATE INDEX IF NOT EXISTS `idx_objver_versions_asof`
  ON `pangolin_objectversioning_versions` (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `effective_from`);

CREATE TABLE `pangolin_objectversioning_labels_v051` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `object_type` TEXT NOT NULL,
  `object_id` TEXT NOT NULL,
  `label` TEXT NOT NULL,
  `version_id` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `label`)
);

INSERT INTO `pangolin_objectversioning_labels_v051`
  (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `label`, `version_id`, `updated_at`)
SELECT `tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `label`, `version_id`, `updated_at`
FROM `pangolin_objectversioning_labels`;

DROP TABLE `pangolin_objectversioning_labels`;
ALTER TABLE `pangolin_objectversioning_labels_v051` RENAME TO `pangolin_objectversioning_labels`;

CREATE TABLE `pangolin_objectversioning_pins_v051` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `version_id` TEXT NOT NULL,
  `holder` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `version_id`, `holder`)
);

INSERT INTO `pangolin_objectversioning_pins_v051`
  (`tenant_id`, `scope_kind`, `scope_id`, `version_id`, `holder`, `created_at`)
SELECT `tenant_id`, `scope_kind`, `scope_id`, `version_id`, `holder`, `created_at`
FROM `pangolin_objectversioning_pins`;

DROP TABLE `pangolin_objectversioning_pins`;
ALTER TABLE `pangolin_objectversioning_pins_v051` RENAME TO `pangolin_objectversioning_pins`;
-- +goose Down
SELECT 1;
