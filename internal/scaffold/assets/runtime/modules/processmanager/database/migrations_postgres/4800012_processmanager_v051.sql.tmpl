-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
  cname text;
BEGIN
  FOR cname IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'pangolin_processmanager.instances'::regclass
      AND contype = 'u'
  LOOP
    EXECUTE format('ALTER TABLE pangolin_processmanager.instances DROP CONSTRAINT %I', cname);
  END LOOP;
END $$;
-- +goose StatementEnd

ALTER TABLE pangolin_processmanager.instances
  ADD CONSTRAINT uq_pm_owner_type_corr UNIQUE (tenant_id, scope_kind, scope_id, process_type, correlation_id);

DROP INDEX IF EXISTS pangolin_processmanager.idx_pm_instances_state;
CREATE INDEX idx_pm_instances_state
  ON pangolin_processmanager.instances (tenant_id, scope_kind, scope_id, process_type, state);

DROP POLICY IF EXISTS pm_instances_owner ON pangolin_processmanager.instances;
CREATE POLICY pm_instances_owner ON pangolin_processmanager.instances TO pangolin_app
  USING (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  )
  WITH CHECK (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  );
-- +goose Down
SELECT 1;
