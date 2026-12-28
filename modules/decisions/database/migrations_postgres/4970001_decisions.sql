-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_decisions;
GRANT USAGE ON SCHEMA pangolin_decisions TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_decisions.decision_logs (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  decision_id varchar(128) NOT NULL,
  parent_decision_id varchar(128) NOT NULL DEFAULT '',
  decision_name varchar(150) NOT NULL,
  provider varchar(64) NOT NULL DEFAULT '',
  model_version varchar(128) NOT NULL DEFAULT '',
  resolution_source varchar(32) NOT NULL DEFAULT '',
  determined boolean NOT NULL,
  confidence double precision,
  undetermined_code varchar(64) NOT NULL DEFAULT '',
  undetermined_message text NOT NULL DEFAULT '',
  input_redacted text,
  output_redacted text,
  duration_ms bigint NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, decision_id)
);

CREATE INDEX IF NOT EXISTS idx_decisions_logs_lookup
  ON pangolin_decisions.decision_logs (tenant_id, scope_kind, scope_id, decision_name, created_at DESC);

GRANT SELECT, INSERT ON pangolin_decisions.decision_logs TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_decisions.decision_logs ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_decisions.decision_logs FORCE ROW LEVEL SECURITY;
CREATE POLICY decisions_logs_app ON pangolin_decisions.decision_logs TO pangolin_app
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
CREATE POLICY decisions_logs_worker ON pangolin_decisions.decision_logs TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
