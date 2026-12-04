-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_webhook;

CREATE TABLE IF NOT EXISTS pangolin_webhook.subscriptions (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  target_url text NOT NULL,
  events_json text NOT NULL,
  primary_secret text NOT NULL,
  secondary_secret text NOT NULL DEFAULT '',
  secondary_expires_at timestamptz,
  active boolean NOT NULL DEFAULT true,
  disabled_reason text NOT NULL DEFAULT '',
  consecutive_failures integer NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_webhook_subs_tenant
  ON pangolin_webhook.subscriptions (tenant_id, active);

CREATE TABLE IF NOT EXISTS pangolin_webhook.deliveries (
  id text PRIMARY KEY,
  subscription_id text NOT NULL REFERENCES pangolin_webhook.subscriptions(id) ON DELETE CASCADE,
  tenant_id text NOT NULL,
  event_name text NOT NULL,
  payload_json text NOT NULL,
  status text NOT NULL CHECK (status IN ('pending', 'succeeded', 'dead')),
  attempts integer NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL,
  last_http_status integer NOT NULL DEFAULT 0,
  last_error text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  completed_at timestamptz
);

CREATE INDEX IF NOT EXISTS idx_webhook_del_due
  ON pangolin_webhook.deliveries (status, next_attempt_at);

ALTER TABLE pangolin_webhook.subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_webhook.subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY webhook_sub_owner ON pangolin_webhook.subscriptions TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY webhook_sub_worker ON pangolin_webhook.subscriptions TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_webhook.deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_webhook.deliveries FORCE ROW LEVEL SECURITY;
CREATE POLICY webhook_del_owner ON pangolin_webhook.deliveries TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY webhook_del_worker ON pangolin_webhook.deliveries TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_webhook TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_webhook.subscriptions, pangolin_webhook.deliveries TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
