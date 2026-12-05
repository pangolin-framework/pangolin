-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_workflow;

CREATE TABLE IF NOT EXISTS pangolin_workflow.instances (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  workflow_name text NOT NULL,
  status text NOT NULL,
  current_step text NOT NULL DEFAULT '',
  state_json text NOT NULL DEFAULT '{}',
  state_format text NOT NULL DEFAULT 'pangolin/v1',
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  wait_event_name text NOT NULL DEFAULT '',
  wait_event_key text NOT NULL DEFAULT '',
  next_wake_at timestamptz NULL,
  retry_count integer NOT NULL DEFAULT 0 CHECK (retry_count >= 0),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  completed_at timestamptz NULL
);

CREATE INDEX IF NOT EXISTS idx_workflow_instances_due
  ON pangolin_workflow.instances (status, next_wake_at);

CREATE INDEX IF NOT EXISTS idx_workflow_instances_tenant
  ON pangolin_workflow.instances (tenant_id, workflow_name, status);

CREATE TABLE IF NOT EXISTS pangolin_workflow.events (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  event_name text NOT NULL,
  event_key text NOT NULL,
  payload_json text NOT NULL DEFAULT '{}',
  published_at timestamptz NOT NULL,
  consumed_at timestamptz NULL
);

CREATE INDEX IF NOT EXISTS idx_workflow_events_lookup
  ON pangolin_workflow.events (tenant_id, event_name, event_key, consumed_at);

CREATE TABLE IF NOT EXISTS pangolin_workflow.subscriptions (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  instance_id text NOT NULL,
  event_name text NOT NULL,
  event_key text NOT NULL,
  created_at timestamptz NOT NULL,
  UNIQUE (tenant_id, instance_id, event_name, event_key)
);

CREATE INDEX IF NOT EXISTS idx_workflow_subs_match
  ON pangolin_workflow.subscriptions (tenant_id, event_name, event_key);

CREATE TABLE IF NOT EXISTS pangolin_workflow.errors (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  instance_id text NOT NULL,
  step_name text NOT NULL,
  message text NOT NULL,
  attempt integer NOT NULL CHECK (attempt >= 1),
  occurred_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_workflow_errors_inst
  ON pangolin_workflow.errors (tenant_id, instance_id, occurred_at DESC);

ALTER TABLE pangolin_workflow.instances ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_workflow.instances FORCE ROW LEVEL SECURITY;
CREATE POLICY wf_instances_owner ON pangolin_workflow.instances TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY wf_instances_worker ON pangolin_workflow.instances TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_workflow.events ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_workflow.events FORCE ROW LEVEL SECURITY;
CREATE POLICY wf_events_owner ON pangolin_workflow.events TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY wf_events_worker ON pangolin_workflow.events TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_workflow.subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_workflow.subscriptions FORCE ROW LEVEL SECURITY;
CREATE POLICY wf_subs_owner ON pangolin_workflow.subscriptions TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY wf_subs_worker ON pangolin_workflow.subscriptions TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_workflow.errors ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_workflow.errors FORCE ROW LEVEL SECURITY;
CREATE POLICY wf_errors_owner ON pangolin_workflow.errors TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY wf_errors_worker ON pangolin_workflow.errors TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_workflow TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_workflow.instances, pangolin_workflow.events, pangolin_workflow.subscriptions, pangolin_workflow.errors TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
