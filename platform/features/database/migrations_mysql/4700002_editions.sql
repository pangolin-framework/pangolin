-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_features_editions` (
  `id` VARCHAR(128) NOT NULL,
  `code` VARCHAR(128) NOT NULL,
  `display_name` VARCHAR(255) NOT NULL,
  `description` TEXT NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_features_editions_code` (`code`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_features_edition_features` (
  `edition_id` VARCHAR(128) NOT NULL,
  `feature_name` VARCHAR(191) NOT NULL,
  `feature_value` TEXT NOT NULL,
  PRIMARY KEY (`edition_id`, `feature_name`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_features_tenant_editions` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `edition_id` VARCHAR(128) NOT NULL,
  `assigned_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_features_tenant_overrides` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `feature_name` VARCHAR(191) NOT NULL,
  `feature_value` TEXT NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `feature_name`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
