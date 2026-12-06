-- +goose Up
ALTER TABLE pangolin_webhook.deliveries
  ADD COLUMN IF NOT EXISTS scope_kind text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS scope_id text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS lease_token text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS lease_until timestamptz;

UPDATE pangolin_webhook.deliveries d
SET scope_kind = s.scope_kind,
    scope_id = s.scope_id
FROM pangolin_webhook.subscriptions s
WHERE s.id = d.subscription_id
  AND s.tenant_id = d.tenant_id
  AND d.scope_kind = '' AND d.scope_id = '';

CREATE INDEX IF NOT EXISTS idx_webhook_subs_owner
  ON pangolin_webhook.subscriptions (tenant_id, scope_kind, scope_id, active);

DROP INDEX IF EXISTS pangolin_webhook.idx_webhook_del_due;
CREATE INDEX idx_webhook_del_due
  ON pangolin_webhook.deliveries (status, next_attempt_at, lease_until);

CREATE INDEX IF NOT EXISTS idx_webhook_del_owner
  ON pangolin_webhook.deliveries (tenant_id, scope_kind, scope_id, subscription_id, created_at DESC);

DROP POLICY IF EXISTS webhook_sub_owner ON pangolin_webhook.subscriptions;
CREATE POLICY webhook_sub_owner ON pangolin_webhook.subscriptions TO pangolin_app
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

DROP POLICY IF EXISTS webhook_del_owner ON pangolin_webhook.deliveries;
CREATE POLICY webhook_del_owner ON pangolin_webhook.deliveries TO pangolin_app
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

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS webhook_sub_deployment ON pangolin_webhook.subscriptions';
  EXECUTE format('CREATE POLICY webhook_sub_deployment ON pangolin_webhook.subscriptions TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS webhook_del_deployment ON pangolin_webhook.deliveries';
  EXECUTE format('CREATE POLICY webhook_del_deployment ON pangolin_webhook.deliveries TO %I USING (true) WITH CHECK (true)', current_user);
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
