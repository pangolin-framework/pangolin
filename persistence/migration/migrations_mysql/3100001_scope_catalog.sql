-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_resource_scopes` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`),
  CONSTRAINT `chk_pangolin_scope_tenant_id` CHECK (`scope_kind` <> 'tenant' OR `scope_id` = `tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
