-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_role_templates` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `target_scope_kind` TEXT NOT NULL CHECK (length(trim(`target_scope_kind`)) > 0 AND `target_scope_kind` <> '*'),
  `role_id` TEXT NOT NULL CHECK (length(trim(`role_id`)) > 0),
  `name` TEXT NOT NULL,
  `name_norm` TEXT NOT NULL,
  `description` TEXT NOT NULL DEFAULT '',
  `is_static` INTEGER NOT NULL DEFAULT 0 CHECK (`is_static` IN (0, 1)),
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `target_scope_kind`, `role_id`),
  UNIQUE (`tenant_id`, `target_scope_kind`, `name_norm`)
);

CREATE TABLE IF NOT EXISTS `pangolin_security_role_template_grants` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `target_scope_kind` TEXT NOT NULL,
  `role_id` TEXT NOT NULL,
  `permission` TEXT NOT NULL CHECK (length(trim(`permission`)) > 0),
  `decision` TEXT NOT NULL CHECK (`decision` IN ('allow', 'deny')),
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `target_scope_kind`, `role_id`, `permission`),
  FOREIGN KEY (`tenant_id`, `target_scope_kind`, `role_id`)
    REFERENCES `pangolin_security_role_templates` (`tenant_id`, `target_scope_kind`, `role_id`)
    ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS `idx_role_template_grants_lookup`
  ON `pangolin_security_role_template_grants` (`tenant_id`, `target_scope_kind`, `permission`);
-- +goose Down
SELECT 1;
