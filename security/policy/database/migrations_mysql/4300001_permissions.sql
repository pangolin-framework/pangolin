-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_roles` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `role_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(128) NOT NULL,
  `name_norm` VARCHAR(128) NOT NULL,
  `description` TEXT NOT NULL,
  `is_static` TINYINT(1) NOT NULL DEFAULT 0,
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `role_id`),
  UNIQUE KEY `uq_roles_scope_name` (`tenant_id`, `scope_kind`, `scope_id`, `name_norm`),
  CONSTRAINT `chk_roles_version` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_security_role_assignments` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `role_id` VARCHAR(128) NOT NULL,
  `assigned_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `role_id`),
  KEY `idx_role_assignments_role` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`),
  CONSTRAINT `chk_role_assignments_pkind` CHECK (`principal_kind` IN ('user', 'service')),
  CONSTRAINT `fk_role_assignments_role` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
    REFERENCES `pangolin_security_roles` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_security_permission_grants` (
  `tenant_id` VARCHAR(128) NOT NULL DEFAULT '',
  `scope_kind` VARCHAR(64) NOT NULL DEFAULT '',
  `scope_id` VARCHAR(128) NOT NULL DEFAULT '',
  `provider` VARCHAR(32) NOT NULL,
  `provider_key` VARCHAR(191) NOT NULL,
  `permission` VARCHAR(191) NOT NULL,
  `decision` VARCHAR(16) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `provider`, `provider_key`, `permission`),
  KEY `idx_permission_grants_lookup` (`tenant_id`, `scope_kind`, `scope_id`, `permission`),
  CONSTRAINT `chk_grants_provider` CHECK (`provider` IN ('user', 'role', 'tenant', 'system')),
  CONSTRAINT `chk_grants_decision` CHECK (`decision` IN ('allow', 'deny'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
