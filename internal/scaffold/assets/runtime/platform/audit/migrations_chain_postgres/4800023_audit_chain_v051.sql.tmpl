-- +goose Up
ALTER TABLE pangolin_audit.archives
  ADD COLUMN IF NOT EXISTS last_hash text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_audit_archives_tenant_last_seq
  ON pangolin_audit.archives (tenant_id, last_seq);

ALTER TABLE pangolin_audit.chain_heads ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_audit.chain_heads FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS chain_heads_tenant ON pangolin_audit.chain_heads;
CREATE POLICY chain_heads_tenant ON pangolin_audit.chain_heads TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

ALTER TABLE pangolin_audit.chain_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_audit.chain_links FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS chain_links_tenant ON pangolin_audit.chain_links;
CREATE POLICY chain_links_tenant ON pangolin_audit.chain_links TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

ALTER TABLE pangolin_audit.archives ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_audit.archives FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS archives_tenant ON pangolin_audit.archives;
CREATE POLICY archives_tenant ON pangolin_audit.archives TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

REVOKE UPDATE, DELETE ON pangolin_audit.chain_links, pangolin_audit.archives FROM pangolin_app;

DROP POLICY IF EXISTS audit_records_worker_tenant_select ON pangolin_audit.records;
CREATE POLICY audit_records_worker_tenant_select ON pangolin_audit.records FOR SELECT TO pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

DROP POLICY IF EXISTS audit_records_worker_tenant_delete ON pangolin_audit.records;
CREATE POLICY audit_records_worker_tenant_delete ON pangolin_audit.records FOR DELETE TO pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS chain_heads_deployment ON pangolin_audit.chain_heads';
  EXECUTE format('CREATE POLICY chain_heads_deployment ON pangolin_audit.chain_heads TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS chain_links_deployment ON pangolin_audit.chain_links';
  EXECUTE format('CREATE POLICY chain_links_deployment ON pangolin_audit.chain_links TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS archives_deployment ON pangolin_audit.archives';
  EXECUTE format('CREATE POLICY archives_deployment ON pangolin_audit.archives TO %I USING (true) WITH CHECK (true)', current_user);
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
