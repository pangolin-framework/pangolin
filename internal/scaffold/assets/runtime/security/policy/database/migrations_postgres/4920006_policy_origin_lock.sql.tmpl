-- +goose Up
CREATE TABLE pangolin_security.role_origin_locks (tenant_id VARCHAR(128) NOT NULL, scope_kind VARCHAR(64) NOT NULL, scope_id VARCHAR(128) NOT NULL, principal_kind VARCHAR(32) NOT NULL, principal_id VARCHAR(128) NOT NULL, origin VARCHAR(128) NOT NULL, PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, origin));
ALTER TABLE pangolin_security.role_origin_locks ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_security.role_origin_locks FORCE ROW LEVEL SECURITY;
CREATE POLICY role_origin_locks_tenant ON pangolin_security.role_origin_locks TO pangolin_app, pangolin_worker USING (tenant_id = COALESCE(current_setting('app.tenant_id',true),'')) WITH CHECK (tenant_id = COALESCE(current_setting('app.tenant_id',true),''));
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_security.role_origin_locks TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
