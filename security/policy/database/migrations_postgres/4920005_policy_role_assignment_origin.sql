-- +goose Up
ALTER TABLE pangolin_security.role_assignments
  ADD COLUMN IF NOT EXISTS origin text NOT NULL DEFAULT 'manual';

ALTER TABLE pangolin_security.role_assignments
  DROP CONSTRAINT IF EXISTS role_assignments_pkey;

ALTER TABLE pangolin_security.role_assignments
  ADD PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, role_id, origin);

CREATE INDEX IF NOT EXISTS idx_role_assignments_origin
  ON pangolin_security.role_assignments (tenant_id, scope_kind, scope_id, principal_kind, principal_id, origin);
-- +goose Down
SELECT 1;
