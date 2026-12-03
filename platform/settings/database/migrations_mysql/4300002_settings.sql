-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_settings_meta` (
  `id` INT NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  CONSTRAINT `chk_settings_meta_id` CHECK (`id` = 1),
  CONSTRAINT `chk_settings_meta_ver` CHECK (`version` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
INSERT IGNORE INTO `pangolin_settings_meta` (`id`, `version`) VALUES (1, 0);

CREATE TABLE IF NOT EXISTS `pangolin_settings_entries` (
  `tenant_id` VARCHAR(128) NOT NULL DEFAULT '',
  `scope_kind` VARCHAR(64) NOT NULL DEFAULT '',
  `scope_id` VARCHAR(128) NOT NULL DEFAULT '',
  `user_kind` VARCHAR(32) NOT NULL DEFAULT '',
  `user_id` VARCHAR(128) NOT NULL DEFAULT '',
  `setting_key` VARCHAR(191) NOT NULL,
  `value_json` LONGTEXT NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 1,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `user_kind`, `user_id`, `setting_key`),
  KEY `idx_settings_entries_key` (`setting_key`),
  CONSTRAINT `chk_settings_entries_ver` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
