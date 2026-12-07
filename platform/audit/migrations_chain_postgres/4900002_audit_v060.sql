-- +goose Up
ALTER TABLE pangolin_audit.records
  ADD COLUMN IF NOT EXISTS extra_properties text NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS pangolin_audit.record_attributes (
  record_id text NOT NULL REFERENCES pangolin_audit.records(id) ON DELETE CASCADE,
  tenant_id text NOT NULL,
  attr_key text NOT NULL,
  attr_value text NOT NULL,
  PRIMARY KEY (record_id, attr_key)
);

CREATE INDEX IF NOT EXISTS idx_audit_record_attrs_lookup
  ON pangolin_audit.record_attributes (tenant_id, attr_key, attr_value, record_id);

GRANT SELECT, INSERT, DELETE ON pangolin_audit.record_attributes TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_audit.record_attributes ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_audit.record_attributes FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS record_attributes_tenant ON pangolin_audit.record_attributes;
CREATE POLICY record_attributes_tenant ON pangolin_audit.record_attributes TO pangolin_app, pangolin_worker
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS record_attributes_deployment ON pangolin_audit.record_attributes';
  EXECUTE format('CREATE POLICY record_attributes_deployment ON pangolin_audit.record_attributes TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS record_attributes_host ON pangolin_audit.record_attributes';
    EXECUTE 'CREATE POLICY record_attributes_host ON pangolin_audit.record_attributes TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
