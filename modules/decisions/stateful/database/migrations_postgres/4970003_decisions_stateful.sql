-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_decisions_stateful;
GRANT USAGE ON SCHEMA pangolin_decisions_stateful TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_decisions_stateful.subject_states (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  rule_id varchar(128) NOT NULL,
  subject_key varchar(128) NOT NULL,
  group_key varchar(128) NOT NULL DEFAULT '',
  state varchar(16) NOT NULL,
  pending_since timestamptz,
  clear_since timestamptz,
  active_since timestamptz,
  last_observed_at timestamptz,
  last_event_time timestamptz,
  window_hits_json text NOT NULL DEFAULT '[]',
  due_at timestamptz,
  transition_seq bigint NOT NULL DEFAULT 0,
  last_decision_id varchar(128) NOT NULL DEFAULT '',
  last_undetermined_code varchar(64) NOT NULL DEFAULT '',
  last_evaluated_at timestamptz,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  PRIMARY KEY (tenant_id, scope_kind, scope_id, rule_id, subject_key)
);

CREATE INDEX IF NOT EXISTS idx_stf_subj_group_active
  ON pangolin_decisions_stateful.subject_states (tenant_id, scope_kind, scope_id, rule_id, group_key, state);

CREATE INDEX IF NOT EXISTS idx_stf_subj_due
  ON pangolin_decisions_stateful.subject_states (tenant_id, scope_kind, scope_id, due_at)
  WHERE due_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS pangolin_decisions_stateful.group_states (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  rule_id varchar(128) NOT NULL,
  group_key varchar(128) NOT NULL,
  state varchar(16) NOT NULL,
  clear_since timestamptz,
  active_count bigint NOT NULL DEFAULT 0,
  due_at timestamptz,
  transition_seq bigint NOT NULL DEFAULT 0,
  last_evaluated_at timestamptz,
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  PRIMARY KEY (tenant_id, scope_kind, scope_id, rule_id, group_key)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_decisions_stateful.subject_states, pangolin_decisions_stateful.group_states TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_decisions_stateful.subject_states ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_decisions_stateful.subject_states FORCE ROW LEVEL SECURITY;
CREATE POLICY stf_subj_app ON pangolin_decisions_stateful.subject_states TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY stf_subj_worker ON pangolin_decisions_stateful.subject_states TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_decisions_stateful.group_states ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_decisions_stateful.group_states FORCE ROW LEVEL SECURITY;
CREATE POLICY stf_grp_app ON pangolin_decisions_stateful.group_states TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY stf_grp_worker ON pangolin_decisions_stateful.group_states TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
