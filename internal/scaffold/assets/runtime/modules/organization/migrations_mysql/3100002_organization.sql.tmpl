-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_organization_enterprises` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `id` VARCHAR(128) NOT NULL,
  `slug` VARCHAR(128) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_org_ent_slug` (`tenant_id`, `slug`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS `pangolin_organization_organizations` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `id` VARCHAR(128) NOT NULL,
  `enterprise_id` VARCHAR(128),
  `slug` VARCHAR(128) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_org_slug` (`tenant_id`, `slug`),
  CONSTRAINT `fk_org_enterprise` FOREIGN KEY (`tenant_id`, `enterprise_id`) REFERENCES `pangolin_organization_enterprises` (`tenant_id`, `id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS `pangolin_organization_organization_memberships` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `organization_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `role` VARCHAR(32) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `organization_id`, `principal_kind`, `principal_id`),
  CONSTRAINT `chk_org_mem_role` CHECK (`role` IN ('owner', 'member')),
  CONSTRAINT `fk_org_mem_org` FOREIGN KEY (`tenant_id`, `organization_id`) REFERENCES `pangolin_organization_organizations` (`tenant_id`, `id`),
  CONSTRAINT `fk_org_mem_tenant` FOREIGN KEY (`tenant_id`, `principal_kind`, `principal_id`) REFERENCES `pangolin_security_tenant_memberships` (`tenant_id`, `principal_kind`, `principal_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS `pangolin_organization_enterprise_roles` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `enterprise_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `role` VARCHAR(32) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `enterprise_id`, `principal_kind`, `principal_id`),
  CONSTRAINT `chk_ent_role` CHECK (`role` IN ('owner', 'manager')),
  CONSTRAINT `fk_ent_role_ent` FOREIGN KEY (`tenant_id`, `enterprise_id`) REFERENCES `pangolin_organization_enterprises` (`tenant_id`, `id`),
  CONSTRAINT `fk_ent_role_tenant` FOREIGN KEY (`tenant_id`, `principal_kind`, `principal_id`) REFERENCES `pangolin_security_tenant_memberships` (`tenant_id`, `principal_kind`, `principal_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS `pangolin_organization_owners` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`),
  CONSTRAINT `fk_org_owners_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS `pangolin_organization_scope_grants` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `role` VARCHAR(64) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`),
  CONSTRAINT `chk_grant_principal` CHECK (`principal_kind` = 'service'),
  CONSTRAINT `fk_org_grants_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS `pangolin_organization_restrictions` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `action` VARCHAR(160) NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `action`),
  CONSTRAINT `fk_org_rest_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
