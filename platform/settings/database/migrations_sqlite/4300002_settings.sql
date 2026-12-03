-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_settings_meta` (
  `id` INTEGER PRIMARY KEY CHECK (`id` = 1),
  `version` INTEGER NOT NULL DEFAULT 0 CHECK (`version` >= 0)
);
INSERT OR IGNORE INTO `pangolin_settings_meta` (`id`, `version`) VALUES (1, 0);

CREATE TABLE IF NOT EXISTS `pangolin_settings_entries` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `scope_kind` TEXT NOT NULL DEFAULT '',
  `scope_id` TEXT NOT NULL DEFAULT '',
  `user_kind` TEXT NOT NULL DEFAULT '',
  `user_id` TEXT NOT NULL DEFAULT '',
  `setting_key` TEXT NOT NULL,
  `value_json` TEXT NOT NULL,
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `user_kind`, `user_id`, `setting_key`)
);

CREATE INDEX IF NOT EXISTS `idx_settings_entries_key`
  ON `pangolin_settings_entries` (`setting_key`);
-- +goose Down
SELECT 1;
