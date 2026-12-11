-- +goose Up
-- Explicit operator-reviewed classification; never infer historical IdP grants as manual.
CREATE TABLE IF NOT EXISTS `pangolin_security_legacy_role_origins` (tenant_id VARCHAR(128) NOT NULL, scope_kind VARCHAR(64) NOT NULL, scope_id VARCHAR(128) NOT NULL, principal_kind VARCHAR(32) NOT NULL, principal_id VARCHAR(128) NOT NULL, role_id VARCHAR(128) NOT NULL, origin VARCHAR(128) NOT NULL CHECK (length(trim(origin)) > 0 AND (origin NOT LIKE 'oidc:%' OR origin LIKE 'oidc:%:sha256:%:s:%')), PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin));
CREATE TABLE IF NOT EXISTS `pangolin_security_origin_upgrade_guard` (unclassified_count INTEGER CONSTRAINT legacy_role_origins_require_reconciliation CHECK (unclassified_count = 0));
INSERT INTO `pangolin_security_origin_upgrade_guard` (unclassified_count)
SELECT COUNT(*) FROM `pangolin_security_role_assignments` a WHERE NOT EXISTS (SELECT 1 FROM `pangolin_security_legacy_role_origins` d WHERE a.tenant_id=d.tenant_id AND a.scope_kind=d.scope_kind AND a.scope_id=d.scope_id AND a.principal_kind=d.principal_kind AND a.principal_id=d.principal_id AND a.role_id=d.role_id);
DROP TABLE `pangolin_security_origin_upgrade_guard`;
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
SELECT a.tenant_id, a.scope_kind, a.scope_id, a.principal_kind, a.principal_id, a.role_id, d.origin, a.assigned_at
FROM `pangolin_security_role_assignments` a JOIN `pangolin_security_legacy_role_origins` d ON a.tenant_id=d.tenant_id AND a.scope_kind=d.scope_kind AND a.scope_id=d.scope_id AND a.principal_kind=d.principal_kind AND a.principal_id=d.principal_id AND a.role_id=d.role_id;

DROP TABLE `pangolin_security_role_assignments`;

ALTER TABLE `pangolin_security_role_assignments_v4920005` RENAME TO `pangolin_security_role_assignments`;

CREATE INDEX IF NOT EXISTS `idx_role_assignments_role`
  ON `pangolin_security_role_assignments` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`);

CREATE INDEX IF NOT EXISTS `idx_role_assignments_origin`
  ON `pangolin_security_role_assignments` (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `origin`);
-- +goose Down
SELECT 1;
