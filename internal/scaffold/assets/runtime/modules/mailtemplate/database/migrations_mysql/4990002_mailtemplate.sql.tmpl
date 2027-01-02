-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_mailtemplate_overrides` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `kind` VARCHAR(32) NOT NULL,
  `name` VARCHAR(128) NOT NULL,
  `locale` VARCHAR(32) NOT NULL,
  `subject` TEXT NOT NULL,
  `html_body` MEDIUMTEXT NOT NULL,
  `text_body` MEDIUMTEXT NOT NULL,
  `updated_by` VARCHAR(128) NOT NULL DEFAULT '',
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `kind`, `name`, `locale`),
  KEY `idx_mailtemplate_overrides_lookup` (`tenant_id`, `scope_kind`, `scope_id`, `kind`, `name`),
  CONSTRAINT `chk_mailtemplate_overrides_kind` CHECK (`kind` IN ('template', 'layout')),
  CONSTRAINT `chk_mailtemplate_overrides_version` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
