-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_i18n_meta` (
  `id` INT NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`),
  CONSTRAINT `chk_i18n_meta_id` CHECK (`id` = 1),
  CONSTRAINT `chk_i18n_meta_ver` CHECK (`version` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
INSERT IGNORE INTO `pangolin_i18n_meta` (`id`, `version`) VALUES (1, 0);

CREATE TABLE IF NOT EXISTS `pangolin_i18n_overrides` (
  `tenant_id` VARCHAR(128) NOT NULL DEFAULT '',
  `resource` VARCHAR(128) NOT NULL,
  `locale` VARCHAR(32) NOT NULL,
  `text_key` VARCHAR(191) NOT NULL,
  `text_value` LONGTEXT NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 1,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `resource`, `locale`, `text_key`),
  CONSTRAINT `chk_i18n_overrides_ver` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_i18n_tenant_timezones` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `timezone` VARCHAR(128) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
