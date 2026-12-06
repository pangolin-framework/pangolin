-- +goose Up
DROP PROCEDURE IF EXISTS `pangolin_drop_organization_fks`;
-- +goose StatementBegin
CREATE PROCEDURE `pangolin_drop_organization_fks`()
BEGIN
  DECLARE v_done INT DEFAULT 0;
  DECLARE v_table VARCHAR(128);
  DECLARE v_constraint VARCHAR(128);
  DECLARE cur CURSOR FOR
    SELECT DISTINCT TABLE_NAME, CONSTRAINT_NAME
    FROM information_schema.KEY_COLUMN_USAGE
    WHERE TABLE_SCHEMA = DATABASE()
      AND REFERENCED_TABLE_NAME IS NOT NULL
      AND TABLE_NAME IN (
        'pangolin_organization_enterprises',
        'pangolin_organization_organizations',
        'pangolin_organization_organization_memberships',
        'pangolin_organization_enterprise_roles',
        'pangolin_organization_owners',
        'pangolin_organization_scope_grants',
        'pangolin_organization_restrictions'
      );
  DECLARE CONTINUE HANDLER FOR NOT FOUND SET v_done = 1;

  OPEN cur;
  read_loop: LOOP
    FETCH cur INTO v_table, v_constraint;
    IF v_done = 1 THEN
      LEAVE read_loop;
    END IF;
    SET @drop_fk_sql = CONCAT(
      'ALTER TABLE `',
      REPLACE(v_table, '`', '``'),
      '` DROP FOREIGN KEY `',
      REPLACE(v_constraint, '`', '``'),
      '`'
    );
    PREPARE stmt FROM @drop_fk_sql;
    EXECUTE stmt;
    DEALLOCATE PREPARE stmt;
    SET @drop_fk_sql = NULL;
  END LOOP;
  CLOSE cur;
END
-- +goose StatementEnd
CALL `pangolin_drop_organization_fks`();
DROP PROCEDURE IF EXISTS `pangolin_drop_organization_fks`;

ALTER TABLE `pangolin_organization_enterprises`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_organization_organizations`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_organization_organization_memberships`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_organization_enterprise_roles`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_organization_owners`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_organization_scope_grants`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_organization_restrictions`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

ALTER TABLE `pangolin_organization_organizations`
  ADD CONSTRAINT `fk_org_enterprise` FOREIGN KEY (`tenant_id`, `enterprise_id`)
    REFERENCES `pangolin_organization_enterprises` (`tenant_id`, `id`);
ALTER TABLE `pangolin_organization_organization_memberships`
  ADD CONSTRAINT `fk_org_mem_org` FOREIGN KEY (`tenant_id`, `organization_id`)
    REFERENCES `pangolin_organization_organizations` (`tenant_id`, `id`),
  ADD CONSTRAINT `fk_org_mem_tenant` FOREIGN KEY (`tenant_id`, `principal_kind`, `principal_id`)
    REFERENCES `pangolin_security_tenant_memberships` (`tenant_id`, `principal_kind`, `principal_id`);
ALTER TABLE `pangolin_organization_enterprise_roles`
  ADD CONSTRAINT `fk_ent_role_ent` FOREIGN KEY (`tenant_id`, `enterprise_id`)
    REFERENCES `pangolin_organization_enterprises` (`tenant_id`, `id`),
  ADD CONSTRAINT `fk_ent_role_tenant` FOREIGN KEY (`tenant_id`, `principal_kind`, `principal_id`)
    REFERENCES `pangolin_security_tenant_memberships` (`tenant_id`, `principal_kind`, `principal_id`);
ALTER TABLE `pangolin_organization_owners`
  ADD CONSTRAINT `fk_org_owners_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`)
    REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`);
ALTER TABLE `pangolin_organization_scope_grants`
  ADD CONSTRAINT `fk_org_grants_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`)
    REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`);
ALTER TABLE `pangolin_organization_restrictions`
  ADD CONSTRAINT `fk_org_rest_scope` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`)
    REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`);

DROP TRIGGER IF EXISTS `organization_tenant_owner_qualification`;
-- +goose StatementBegin
CREATE TRIGGER `organization_tenant_owner_qualification`
AFTER UPDATE ON `pangolin_security_tenant_memberships`
FOR EACH ROW
BEGIN
  DECLARE v_done INT DEFAULT 0;
  DECLARE v_tenant VARCHAR(128);
  DECLARE v_kind VARCHAR(64);
  DECLARE v_id VARCHAR(128);
  DECLARE v_state VARCHAR(32);
  DECLARE v_valid_owner INT DEFAULT 0;
  DECLARE v_next_state VARCHAR(32);
  DECLARE v_next_version BIGINT;
  DECLARE cur CURSOR FOR
    SELECT c.`tenant_id`, c.`scope_kind`, c.`scope_id`, c.`state`
    FROM `pangolin_resource_scopes` c
    JOIN `pangolin_organization_owners` own
      ON own.`tenant_id` = c.`tenant_id`
     AND own.`scope_kind` = c.`scope_kind`
     AND own.`scope_id` = c.`scope_id`
    WHERE own.`tenant_id` = NEW.`tenant_id`
      AND own.`principal_kind` = NEW.`principal_kind`
      AND own.`principal_id` = NEW.`principal_id`
      AND own.`state` = 'active'
    ORDER BY c.`tenant_id`, c.`scope_kind`, c.`scope_id`;
  DECLARE CONTINUE HANDLER FOR NOT FOUND SET v_done = 1;

  IF OLD.`state` = 'active' AND NEW.`state` <> 'active' THEN
    OPEN cur;
    read_loop: LOOP
      FETCH cur INTO v_tenant, v_kind, v_id, v_state;
      IF v_done = 1 THEN
        LEAVE read_loop;
      END IF;
      SET v_valid_owner = 0;
      SELECT EXISTS(
        SELECT 1
        FROM `pangolin_organization_owners` own
        JOIN `pangolin_security_tenant_memberships` tm
          ON tm.`tenant_id` = own.`tenant_id`
         AND tm.`principal_kind` = own.`principal_kind`
         AND tm.`principal_id` = own.`principal_id`
        WHERE own.`tenant_id` = v_tenant
          AND own.`scope_kind` = v_kind
          AND own.`scope_id` = v_id
          AND own.`state` = 'active'
          AND tm.`state` = 'active'
          AND NOT (
            tm.`tenant_id` = NEW.`tenant_id`
            AND tm.`principal_kind` = NEW.`principal_kind`
            AND tm.`principal_id` = NEW.`principal_id`
          )
      ) INTO v_valid_owner;
      SET v_next_state = v_state;
      IF v_valid_owner = 0 AND v_state <> 'archived' THEN
        SET v_next_state = 'ownerless';
      END IF;
      UPDATE `pangolin_resource_scopes`
        SET `state` = v_next_state, `version` = `version` + 1
        WHERE `tenant_id` = v_tenant AND `scope_kind` = v_kind AND `scope_id` = v_id;
      SELECT `version` INTO v_next_version
        FROM `pangolin_resource_scopes`
        WHERE `tenant_id` = v_tenant AND `scope_kind` = v_kind AND `scope_id` = v_id;
      IF v_kind = 'org.organization' THEN
        UPDATE `pangolin_organization_organizations`
          SET `state` = v_next_state, `version` = v_next_version
          WHERE `tenant_id` = v_tenant AND `id` = v_id;
      ELSEIF v_kind = 'org.enterprise' THEN
        UPDATE `pangolin_organization_enterprises`
          SET `state` = v_next_state, `version` = v_next_version
          WHERE `tenant_id` = v_tenant AND `id` = v_id;
      END IF;
    END LOOP;
    CLOSE cur;
  END IF;
END
-- +goose StatementEnd
-- +goose Down
SELECT 1;
