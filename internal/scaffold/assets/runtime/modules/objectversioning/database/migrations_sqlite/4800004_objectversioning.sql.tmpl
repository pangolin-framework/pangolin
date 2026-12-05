-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_objectversioning_versions` (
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
  UNIQUE (`tenant_id`, `object_type`, `object_id`, `number`)
);

CREATE INDEX IF NOT EXISTS `idx_objver_versions_asof`
  ON `pangolin_objectversioning_versions` (`tenant_id`, `object_type`, `object_id`, `effective_from`);

CREATE TABLE IF NOT EXISTS `pangolin_objectversioning_labels` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `object_type` TEXT NOT NULL,
  `object_id` TEXT NOT NULL,
  `label` TEXT NOT NULL,
  `version_id` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `object_type`, `object_id`, `label`)
);

CREATE TABLE IF NOT EXISTS `pangolin_objectversioning_pins` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `version_id` TEXT NOT NULL,
  `holder` TEXT NOT NULL,
  `created_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `version_id`, `holder`)
);
-- +goose Down
SELECT 1;
