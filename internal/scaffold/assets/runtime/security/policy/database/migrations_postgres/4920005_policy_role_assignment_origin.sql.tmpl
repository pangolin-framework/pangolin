-- +goose Up
-- Explicit operator-reviewed classification; never infer historical IdP grants as manual.
CREATE TABLE IF NOT EXISTS pangolin_security.legacy_role_origins (tenant_id VARCHAR(128) NOT NULL, scope_kind VARCHAR(64) NOT NULL, scope_id VARCHAR(128) NOT NULL, principal_kind VARCHAR(32) NOT NULL, principal_id VARCHAR(128) NOT NULL, role_id VARCHAR(128) NOT NULL, origin VARCHAR(128) NOT NULL CHECK (length(trim(origin)) > 0 AND (origin NOT LIKE 'oidc:%' OR origin LIKE 'oidc:%:sha256:%:s:%')), PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin));
CREATE TABLE IF NOT EXISTS pangolin_security.origin_upgrade_guard (unclassified_count INTEGER CONSTRAINT legacy_role_origins_require_reconciliation CHECK (unclassified_count = 0));
INSERT INTO pangolin_security.origin_upgrade_guard (unclassified_count)
SELECT COUNT(*) FROM pangolin_security.role_assignments a WHERE NOT EXISTS (SELECT 1 FROM pangolin_security.legacy_role_origins d WHERE a.tenant_id=d.tenant_id AND a.scope_kind=d.scope_kind AND a.scope_id=d.scope_id AND a.principal_kind=d.principal_kind AND a.principal_id=d.principal_id AND a.role_id=d.role_id);
DROP TABLE pangolin_security.origin_upgrade_guard;
ALTER TABLE pangolin_security.role_assignments
  ADD COLUMN IF NOT EXISTS origin text NOT NULL DEFAULT 'manual';

ALTER TABLE pangolin_security.role_assignments
  DROP CONSTRAINT IF EXISTS role_assignments_pkey;

ALTER TABLE pangolin_security.role_assignments
  ADD PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin);

CREATE INDEX IF NOT EXISTS idx_role_assignments_origin
  ON pangolin_security.role_assignments (tenant_id, scope_kind, scope_id, principal_kind, principal_id, origin);
INSERT INTO pangolin_security.role_assignments (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin, assigned_at)
SELECT a.tenant_id, a.scope_kind, a.scope_id, a.principal_kind, a.principal_id, a.role_id, d.origin, a.assigned_at FROM pangolin_security.role_assignments a JOIN pangolin_security.legacy_role_origins d ON a.tenant_id=d.tenant_id AND a.scope_kind=d.scope_kind AND a.scope_id=d.scope_id AND a.principal_kind=d.principal_kind AND a.principal_id=d.principal_id AND a.role_id=d.role_id WHERE a.origin='manual' AND d.origin<>'manual';
DELETE FROM pangolin_security.role_assignments a WHERE a.origin='manual' AND NOT EXISTS (SELECT 1 FROM pangolin_security.legacy_role_origins d WHERE a.tenant_id=d.tenant_id AND a.scope_kind=d.scope_kind AND a.scope_id=d.scope_id AND a.principal_kind=d.principal_kind AND a.principal_id=d.principal_id AND a.role_id=d.role_id AND d.origin='manual');
-- +goose Down
SELECT 1;
