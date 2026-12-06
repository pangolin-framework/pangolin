-- +goose Up
ALTER TABLE pangolin_workflow.events
  ADD COLUMN IF NOT EXISTS scope_kind text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS scope_id text NOT NULL DEFAULT '';

ALTER TABLE pangolin_workflow.subscriptions
  ADD COLUMN IF NOT EXISTS scope_kind text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS scope_id text NOT NULL DEFAULT '';

ALTER TABLE pangolin_workflow.errors
  ADD COLUMN IF NOT EXISTS scope_kind text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS scope_id text NOT NULL DEFAULT '';

UPDATE pangolin_workflow.subscriptions s
SET scope_kind = i.scope_kind, scope_id = i.scope_id
FROM pangolin_workflow.instances i
WHERE i.tenant_id = s.tenant_id AND i.id = s.instance_id
  AND s.scope_kind = '' AND s.scope_id = '';

UPDATE pangolin_workflow.errors e
SET scope_kind = i.scope_kind, scope_id = i.scope_id
FROM pangolin_workflow.instances i
WHERE i.tenant_id = e.tenant_id AND i.id = e.instance_id
  AND e.scope_kind = '' AND e.scope_id = '';

-- +goose StatementBegin
DO $$
DECLARE
  cname text;
BEGIN
  FOR cname IN
    SELECT conname
    FROM pg_constraint
    WHERE conrelid = 'pangolin_workflow.subscriptions'::regclass
      AND contype = 'u'
  LOOP
    EXECUTE format('ALTER TABLE pangolin_workflow.subscriptions DROP CONSTRAINT %I', cname);
  END LOOP;
END $$;
-- +goose StatementEnd

ALTER TABLE pangolin_workflow.subscriptions
  ADD CONSTRAINT uq_wf_sub UNIQUE (tenant_id, scope_kind, scope_id, instance_id, event_name, event_key);

DROP INDEX IF EXISTS pangolin_workflow.idx_workflow_events_lookup;
CREATE INDEX idx_workflow_events_lookup
  ON pangolin_workflow.events (tenant_id, scope_kind, scope_id, event_name, event_key, consumed_at);

DROP INDEX IF EXISTS pangolin_workflow.idx_workflow_subs_match;
CREATE INDEX idx_workflow_subs_match
  ON pangolin_workflow.subscriptions (tenant_id, scope_kind, scope_id, event_name, event_key);

DROP INDEX IF EXISTS pangolin_workflow.idx_workflow_errors_inst;
CREATE INDEX idx_workflow_errors_inst
  ON pangolin_workflow.errors (tenant_id, scope_kind, scope_id, instance_id, occurred_at DESC);

CREATE INDEX IF NOT EXISTS idx_workflow_instances_owner
  ON pangolin_workflow.instances (tenant_id, scope_kind, scope_id, workflow_name, status);

DROP POLICY IF EXISTS wf_instances_owner ON pangolin_workflow.instances;
CREATE POLICY wf_instances_owner ON pangolin_workflow.instances TO pangolin_app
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

DROP POLICY IF EXISTS wf_events_owner ON pangolin_workflow.events;
CREATE POLICY wf_events_owner ON pangolin_workflow.events TO pangolin_app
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

DROP POLICY IF EXISTS wf_subs_owner ON pangolin_workflow.subscriptions;
CREATE POLICY wf_subs_owner ON pangolin_workflow.subscriptions TO pangolin_app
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

DROP POLICY IF EXISTS wf_errors_owner ON pangolin_workflow.errors;
CREATE POLICY wf_errors_owner ON pangolin_workflow.errors TO pangolin_app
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
