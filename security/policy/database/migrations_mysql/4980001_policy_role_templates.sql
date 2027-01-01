-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_role_templates` (
  `tenant_id` VARCHAR(128) NOT NULL DEFAULT '',
  `target_scope_kind` VARCHAR(64) NOT NULL,
  `role_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(128) NOT NULL,
  `name_norm` VARCHAR(128) NOT NULL,
  `description` TEXT NOT NULL,
  `is_static` TINYINT(1) NOT NULL DEFAULT 0,
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `target_scope_kind`, `role_id`),
  UNIQUE KEY `uq_role_templates_name` (`tenant_id`, `target_scope_kind`, `name_norm`),
  CONSTRAINT `chk_role_templates_version` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `pangolin_security_role_template_grants` (
  `tenant_id` VARCHAR(128) NOT NULL DEFAULT '',
  `target_scope_kind` VARCHAR(64) NOT NULL,
  `role_id` VARCHAR(128) NOT NULL,
  `permission` VARCHAR(191) NOT NULL,
  `decision` VARCHAR(16) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `target_scope_kind`, `role_id`, `permission`),
  KEY `idx_role_template_grants_lookup` (`tenant_id`, `target_scope_kind`, `permission`),
  CONSTRAINT `chk_role_template_grants_decision` CHECK (`decision` IN ('allow', 'deny')),
  CONSTRAINT `fk_role_template_grants_tpl` FOREIGN KEY (`tenant_id`, `target_scope_kind`, `role_id`)
    REFERENCES `pangolin_security_role_templates` (`tenant_id`, `target_scope_kind`, `role_id`)
    ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
