-- pangolin:preflight-for 3100002
-- +goose Up
-- On fresh databases the catalog may not exist yet. Each group below
-- depends only on its own external FK parent. 3100002 creates the rest.
-- Always run with writers stopped: MySQL DDL commits between statements.
DROP PROCEDURE IF EXISTS pangolin_prepare_organization;
-- +goose StatementBegin
CREATE PROCEDURE pangolin_prepare_organization()
BEGIN
  DECLARE tenant_bin, scope_bin, has_ent, has_org, has_members, has_fk BOOLEAN;
  DECLARE ent_collation, org_collation VARCHAR(64);

  SELECT COUNT(*)=3 INTO tenant_bin FROM information_schema.columns
    WHERE table_schema=DATABASE() AND table_name='pangolin_security_tenant_memberships'
      AND column_name IN ('tenant_id','principal_kind','principal_id') AND collation_name='utf8mb4_bin';
  SELECT COUNT(*)=3 INTO scope_bin FROM information_schema.columns
    WHERE table_schema=DATABASE() AND table_name='pangolin_resource_scopes'
      AND column_name IN ('tenant_id','scope_kind','scope_id') AND collation_name='utf8mb4_bin';

  SELECT COUNT(*)>0, MAX(table_collation) INTO has_ent, ent_collation FROM information_schema.tables
    WHERE table_schema=DATABASE() AND table_name='pangolin_organization_enterprises';
  SELECT COUNT(*)>0, MAX(table_collation) INTO has_org, org_collation FROM information_schema.tables
    WHERE table_schema=DATABASE() AND table_name='pangolin_organization_organizations';
  SELECT COUNT(*)>0 INTO has_members FROM information_schema.tables
    WHERE table_schema=DATABASE() AND table_name='pangolin_organization_organization_memberships';

  IF tenant_bin AND NOT has_members THEN
    -- Failed 3100002 leaves the first two tables behind. An interrupted
    -- repair may also leave one converted table or a missing FK.
    IF (has_org AND NOT has_ent) OR
       (has_ent AND COALESCE(ent_collation,'') NOT IN ('utf8mb4_unicode_ci','utf8mb4_bin')) OR
       (has_org AND COALESCE(org_collation,'') NOT IN ('utf8mb4_unicode_ci','utf8mb4_bin')) THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Unexpected Organization schema before 3100002; inspect tables before retry';
    END IF;
    -- Do not drop or reinterpret a custom relationship on a partial install.
    IF EXISTS (
      SELECT 1 FROM information_schema.key_column_usage
      WHERE table_schema=DATABASE() AND referenced_table_name IS NOT NULL
        AND (table_name IN ('pangolin_organization_enterprises','pangolin_organization_organizations')
          OR (referenced_table_schema=DATABASE() AND referenced_table_name IN ('pangolin_organization_enterprises','pangolin_organization_organizations')))
        AND NOT (table_name='pangolin_organization_organizations' AND constraint_name='fk_org_enterprise'
          AND referenced_table_schema=DATABASE() AND referenced_table_name='pangolin_organization_enterprises'
          AND ((column_name='tenant_id' AND referenced_column_name='tenant_id')
            OR (column_name='enterprise_id' AND referenced_column_name='id')))
    ) THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Unexpected Organization foreign key before 3100002; inspect constraints before retry';
    END IF;
    IF has_org THEN
      IF EXISTS (
        SELECT 1 FROM pangolin_organization_organizations o
        LEFT JOIN pangolin_organization_enterprises e
          ON e.tenant_id COLLATE utf8mb4_bin=o.tenant_id COLLATE utf8mb4_bin
         AND e.id COLLATE utf8mb4_bin=o.enterprise_id COLLATE utf8mb4_bin
        WHERE o.enterprise_id IS NOT NULL AND e.id IS NULL
      ) THEN
        SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='Organization parent mismatch under utf8mb4_bin; reconcile tenant_id and enterprise_id before retry';
      END IF;
      SELECT COUNT(*)>0 INTO has_fk FROM information_schema.referential_constraints
        WHERE constraint_schema=DATABASE() AND table_name='pangolin_organization_organizations'
          AND constraint_name='fk_org_enterprise';
      IF has_fk AND (ent_collation<>'utf8mb4_bin' OR org_collation<>'utf8mb4_bin') THEN
        ALTER TABLE pangolin_organization_organizations DROP FOREIGN KEY fk_org_enterprise;
        SET has_fk=FALSE;
      END IF;
    END IF;
    IF has_ent AND ent_collation<>'utf8mb4_bin' THEN
      ALTER TABLE pangolin_organization_enterprises CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
    END IF;
    IF has_org AND org_collation<>'utf8mb4_bin' THEN
      ALTER TABLE pangolin_organization_organizations CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
    END IF;
    IF has_org AND NOT has_fk THEN
      ALTER TABLE pangolin_organization_organizations ADD CONSTRAINT fk_org_enterprise
        FOREIGN KEY (tenant_id,enterprise_id) REFERENCES pangolin_organization_enterprises(tenant_id,id);
    END IF;
    CREATE TABLE IF NOT EXISTS `pangolin_organization_enterprises` (
      `tenant_id` VARCHAR(128) NOT NULL,
      `id` VARCHAR(128) NOT NULL,
      `slug` VARCHAR(128) NOT NULL,
      `state` VARCHAR(32) NOT NULL DEFAULT 'active',
      `version` BIGINT NOT NULL DEFAULT 1,
      PRIMARY KEY (`tenant_id`, `id`),
      UNIQUE KEY `uq_org_ent_slug` (`tenant_id`, `slug`)
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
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
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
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
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
  END IF;
  IF tenant_bin THEN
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
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
  END IF;
  IF scope_bin THEN
    CREATE TABLE IF NOT EXISTS `pangolin_organization_owners` (
      `tenant_id` VARCHAR(128) NOT NULL,
      `scope_kind` VARCHAR(64) NOT NULL,
      `scope_id` VARCHAR(128) NOT NULL,
      `principal_kind` VARCHAR(32) NOT NULL,
      `principal_id` VARCHAR(128) NOT NULL,
      `state` VARCHAR(32) NOT NULL DEFAULT 'active',
      PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`),
      CONSTRAINT `fk_org_owners_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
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
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
    CREATE TABLE IF NOT EXISTS `pangolin_organization_restrictions` (
      `tenant_id` VARCHAR(128) NOT NULL,
      `scope_kind` VARCHAR(64) NOT NULL,
      `scope_id` VARCHAR(128) NOT NULL,
      `action` VARCHAR(160) NOT NULL,
      PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `action`),
      CONSTRAINT `fk_org_rest_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`) REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`)
    ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
  END IF;
END
-- +goose StatementEnd
CALL pangolin_prepare_organization();
DROP PROCEDURE pangolin_prepare_organization;

-- +goose Down
SELECT 1;
