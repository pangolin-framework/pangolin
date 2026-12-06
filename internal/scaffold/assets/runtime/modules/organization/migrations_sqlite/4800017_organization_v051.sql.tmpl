-- +goose Up
DROP TRIGGER IF EXISTS `organization_tenant_owner_qualification`;
-- +goose StatementBegin
CREATE TRIGGER `organization_tenant_owner_qualification`
AFTER UPDATE OF `state` ON `pangolin_security_tenant_memberships`
FOR EACH ROW
WHEN OLD.`state` = 'active' AND NEW.`state` <> 'active'
BEGIN
  UPDATE `pangolin_resource_scopes`
  SET
    `state` = CASE
      WHEN `state` <> 'archived' AND NOT EXISTS (
        SELECT 1
        FROM `pangolin_organization_owners` own2
        JOIN `pangolin_security_tenant_memberships` tm2
          ON tm2.`tenant_id` = own2.`tenant_id`
         AND tm2.`principal_kind` = own2.`principal_kind`
         AND tm2.`principal_id` = own2.`principal_id`
        WHERE own2.`tenant_id` = `pangolin_resource_scopes`.`tenant_id`
          AND own2.`scope_kind` = `pangolin_resource_scopes`.`scope_kind`
          AND own2.`scope_id` = `pangolin_resource_scopes`.`scope_id`
          AND own2.`state` = 'active'
          AND tm2.`state` = 'active'
      ) THEN 'ownerless'
      ELSE `state`
    END,
    `version` = `version` + 1
  WHERE EXISTS (
    SELECT 1
    FROM `pangolin_organization_owners` own
    WHERE own.`tenant_id` = `pangolin_resource_scopes`.`tenant_id`
      AND own.`scope_kind` = `pangolin_resource_scopes`.`scope_kind`
      AND own.`scope_id` = `pangolin_resource_scopes`.`scope_id`
      AND own.`tenant_id` = NEW.`tenant_id`
      AND own.`principal_kind` = NEW.`principal_kind`
      AND own.`principal_id` = NEW.`principal_id`
      AND own.`state` = 'active'
  );

  UPDATE `pangolin_organization_organizations`
  SET
    `state` = (
      SELECT c.`state` FROM `pangolin_resource_scopes` c
      WHERE c.`tenant_id` = `pangolin_organization_organizations`.`tenant_id`
        AND c.`scope_kind` = 'org.organization'
        AND c.`scope_id` = `pangolin_organization_organizations`.`id`
    ),
    `version` = (
      SELECT c.`version` FROM `pangolin_resource_scopes` c
      WHERE c.`tenant_id` = `pangolin_organization_organizations`.`tenant_id`
        AND c.`scope_kind` = 'org.organization'
        AND c.`scope_id` = `pangolin_organization_organizations`.`id`
    )
  WHERE EXISTS (
    SELECT 1
    FROM `pangolin_organization_owners` own
    WHERE own.`tenant_id` = `pangolin_organization_organizations`.`tenant_id`
      AND own.`scope_kind` = 'org.organization'
      AND own.`scope_id` = `pangolin_organization_organizations`.`id`
      AND own.`tenant_id` = NEW.`tenant_id`
      AND own.`principal_kind` = NEW.`principal_kind`
      AND own.`principal_id` = NEW.`principal_id`
      AND own.`state` = 'active'
  );

  UPDATE `pangolin_organization_enterprises`
  SET
    `state` = (
      SELECT c.`state` FROM `pangolin_resource_scopes` c
      WHERE c.`tenant_id` = `pangolin_organization_enterprises`.`tenant_id`
        AND c.`scope_kind` = 'org.enterprise'
        AND c.`scope_id` = `pangolin_organization_enterprises`.`id`
    ),
    `version` = (
      SELECT c.`version` FROM `pangolin_resource_scopes` c
      WHERE c.`tenant_id` = `pangolin_organization_enterprises`.`tenant_id`
        AND c.`scope_kind` = 'org.enterprise'
        AND c.`scope_id` = `pangolin_organization_enterprises`.`id`
    )
  WHERE EXISTS (
    SELECT 1
    FROM `pangolin_organization_owners` own
    WHERE own.`tenant_id` = `pangolin_organization_enterprises`.`tenant_id`
      AND own.`scope_kind` = 'org.enterprise'
      AND own.`scope_id` = `pangolin_organization_enterprises`.`id`
      AND own.`tenant_id` = NEW.`tenant_id`
      AND own.`principal_kind` = NEW.`principal_kind`
      AND own.`principal_id` = NEW.`principal_id`
      AND own.`state` = 'active'
  );
END;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
