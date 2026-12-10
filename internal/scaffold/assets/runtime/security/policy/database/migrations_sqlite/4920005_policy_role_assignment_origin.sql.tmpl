-- +goose Up
CREATE TABLE `pangolin_security_role_assignments_v4920005` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL CHECK (`principal_kind` IN ('user', 'service')),
  `principal_id` TEXT NOT NULL,
  `role_id` TEXT NOT NULL,
  `origin` TEXT NOT NULL DEFAULT 'manual',
  `assigned_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `role_id`, `origin`),
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
    REFERENCES `pangolin_security_roles` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
);

INSERT INTO `pangolin_security_role_assignments_v4920005` (
  `tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `role_id`, `origin`, `assigned_at`
)
SELECT
  `tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `role_id`, 'manual', `assigned_at`
FROM `pangolin_security_role_assignments`;

DROP TABLE `pangolin_security_role_assignments`;

ALTER TABLE `pangolin_security_role_assignments_v4920005` RENAME TO `pangolin_security_role_assignments`;

CREATE INDEX IF NOT EXISTS `idx_role_assignments_role`
  ON `pangolin_security_role_assignments` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`);

CREATE INDEX IF NOT EXISTS `idx_role_assignments_origin`
  ON `pangolin_security_role_assignments` (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `origin`);
-- +goose Down
SELECT 1;
