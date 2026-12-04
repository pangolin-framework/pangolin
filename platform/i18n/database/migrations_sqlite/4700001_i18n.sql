-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_i18n_meta` (
  `id` INTEGER PRIMARY KEY CHECK (`id` = 1),
  `version` INTEGER NOT NULL DEFAULT 0 CHECK (`version` >= 0)
);
INSERT OR IGNORE INTO `pangolin_i18n_meta` (`id`, `version`) VALUES (1, 0);

CREATE TABLE IF NOT EXISTS `pangolin_i18n_overrides` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `resource` TEXT NOT NULL,
  `locale` TEXT NOT NULL,
  `text_key` TEXT NOT NULL,
  `text_value` TEXT NOT NULL,
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `resource`, `locale`, `text_key`)
);

CREATE TABLE IF NOT EXISTS `pangolin_i18n_tenant_timezones` (
  `tenant_id` TEXT PRIMARY KEY,
  `timezone` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL
);
-- +goose Down
SELECT 1;
