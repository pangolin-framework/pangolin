-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_organization_enterprises` (
  `tenant_id` TEXT NOT NULL,
  `id` TEXT NOT NULL,
  `slug` TEXT NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'active',
  `version` INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE (`tenant_id`, `slug`)
);
CREATE TABLE IF NOT EXISTS `pangolin_organization_organizations` (
  `tenant_id` TEXT NOT NULL,
  `id` TEXT NOT NULL,
  `enterprise_id` TEXT,
  `slug` TEXT NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'active',
  `version` INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE (`tenant_id`, `slug`),
  FOREIGN KEY (`tenant_id`, `enterprise_id`) REFERENCES `pangolin_organization_enterprises` (`tenant_id`, `id`)
);
CREATE TABLE IF NOT EXISTS `pangolin_organization_organization_memberships` (
  `tenant_id` TEXT NOT NULL,
  `organization_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `role` TEXT NOT NULL CHECK (`role` IN ('owner', 'member')),
  `state` TEXT NOT NULL DEFAULT 'active',
  `version` INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `organization_id`, `principal_kind`, `principal_id`),
  FOREIGN KEY (`tenant_id`, `organization_id`) REFERENCES `pangolin_organization_organizations` (`tenant_id`, `id`),
  FOREIGN KEY (`tenant_id`, `principal_kind`, `principal_id`) REFERENCES `pangolin_security_tenant_memberships` (`tenant_id`, `principal_kind`, `principal_id`)
);
CREATE TABLE IF NOT EXISTS `pangolin_organization_enterprise_roles` (
  `tenant_id` TEXT NOT NULL,
  `enterprise_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `role` TEXT NOT NULL CHECK (`role` IN ('owner', 'manager')),
  `state` TEXT NOT NULL DEFAULT 'active',
  `version` INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `enterprise_id`, `principal_kind`, `principal_id`),
  FOREIGN KEY (`tenant_id`, `enterprise_id`) REFERENCES `pangolin_organization_enterprises` (`tenant_id`, `id`),
  FOREIGN KEY (`tenant_id`, `principal_kind`, `principal_id`) REFERENCES `pangolin_security_tenant_memberships` (`tenant_id`, `principal_kind`, `principal_id`)
);
CREATE TABLE IF NOT EXISTS `pangolin_organization_owners` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL,
  `principal_id` TEXT NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'active',
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`),
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
);
CREATE TABLE IF NOT EXISTS `pangolin_organization_scope_grants` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL CHECK (`principal_kind` = 'service'),
  `principal_id` TEXT NOT NULL,
  `role` TEXT NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'active',
  `version` INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`),
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
);
CREATE TABLE IF NOT EXISTS `pangolin_organization_restrictions` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `action` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `action`),
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
);
-- +goose Down
SELECT 1;
