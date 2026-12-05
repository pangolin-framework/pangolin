-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_statemachine;

CREATE TABLE IF NOT EXISTS pangolin_statemachine.history (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  machine_name text NOT NULL,
  entity_type text NOT NULL,
  entity_id text NOT NULL,
  from_state text NOT NULL,
  to_state text NOT NULL,
  "trigger" text NOT NULL,
  actor_kind text NOT NULL,
  actor_id text NOT NULL,
  reason text NOT NULL DEFAULT '',
  at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_statemachine_history_entity
  ON pangolin_statemachine.history (tenant_id, scope_kind, scope_id, entity_type, entity_id, at DESC);

ALTER TABLE pangolin_statemachine.history ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_statemachine.history FORCE ROW LEVEL SECURITY;
CREATE POLICY statemachine_history_owner ON pangolin_statemachine.history TO pangolin_app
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
CREATE POLICY statemachine_history_worker ON pangolin_statemachine.history TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_statemachine TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_statemachine.history TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
