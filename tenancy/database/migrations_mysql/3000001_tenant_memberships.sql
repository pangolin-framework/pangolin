-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_security_tenant_memberships` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `state` VARCHAR(32) NOT NULL,
  `revision` BIGINT NOT NULL,
  PRIMARY KEY (`tenant_id`, `principal_kind`, `principal_id`),
  CONSTRAINT `chk_tm_principal_kind` CHECK (`principal_kind` IN ('user', 'service')),
  CONSTRAINT `chk_tm_state` CHECK (`state` IN ('active', 'revoked')),
  CONSTRAINT `chk_tm_revision` CHECK (`revision` > 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
