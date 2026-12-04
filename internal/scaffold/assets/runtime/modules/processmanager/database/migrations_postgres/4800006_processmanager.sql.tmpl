-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_processmanager;

CREATE TABLE IF NOT EXISTS pangolin_processmanager.instances (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  process_type text NOT NULL,
  correlation_id text NOT NULL,
  state text NOT NULL,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  timeout_token text NOT NULL DEFAULT '',
  data_json text NOT NULL DEFAULT '{}',
  completed boolean NOT NULL DEFAULT false,
  failed boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  UNIQUE (tenant_id, process_type, correlation_id)
);

CREATE INDEX IF NOT EXISTS idx_pm_instances_state
  ON pangolin_processmanager.instances (tenant_id, process_type, state);

ALTER TABLE pangolin_processmanager.instances ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_processmanager.instances FORCE ROW LEVEL SECURITY;
CREATE POLICY pm_instances_owner ON pangolin_processmanager.instances TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY pm_instances_worker ON pangolin_processmanager.instances TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_processmanager TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_processmanager.instances TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
