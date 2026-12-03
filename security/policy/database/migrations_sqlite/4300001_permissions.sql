-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_roles` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `role_id` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `name_norm` TEXT NOT NULL,
  `description` TEXT NOT NULL DEFAULT '',
  `is_static` INTEGER NOT NULL DEFAULT 0 CHECK (`is_static` IN (0, 1)),
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `role_id`),
  UNIQUE (`tenant_id`, `scope_kind`, `scope_id`, `name_norm`)
);

CREATE TABLE IF NOT EXISTS `pangolin_security_role_assignments` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL CHECK (`principal_kind` IN ('user', 'service')),
  `principal_id` TEXT NOT NULL,
  `role_id` TEXT NOT NULL,
  `assigned_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `role_id`),
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
    REFERENCES `pangolin_security_roles` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
);

CREATE INDEX IF NOT EXISTS `idx_role_assignments_role`
  ON `pangolin_security_role_assignments` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`);

CREATE TABLE IF NOT EXISTS `pangolin_security_permission_grants` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `scope_kind` TEXT NOT NULL DEFAULT '',
  `scope_id` TEXT NOT NULL DEFAULT '',
  `provider` TEXT NOT NULL CHECK (`provider` IN ('user', 'role', 'tenant', 'system')),
  `provider_key` TEXT NOT NULL,
  `permission` TEXT NOT NULL,
  `decision` TEXT NOT NULL CHECK (`decision` IN ('allow', 'deny')),
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `provider`, `provider_key`, `permission`)
);

CREATE INDEX IF NOT EXISTS `idx_permission_grants_lookup`
  ON `pangolin_security_permission_grants` (`tenant_id`, `scope_kind`, `scope_id`, `permission`);
-- +goose Down
SELECT 1;
