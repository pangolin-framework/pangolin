-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_decisions_stateful_subject_states (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  rule_id TEXT NOT NULL,
  subject_key TEXT NOT NULL,
  group_key TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL,
  pending_since TEXT,
  clear_since TEXT,
  active_since TEXT,
  last_observed_at TEXT,
  last_event_time TEXT,
  window_hits_json TEXT NOT NULL DEFAULT '[]',
  due_at TEXT,
  transition_seq INTEGER NOT NULL DEFAULT 0,
  last_decision_id TEXT NOT NULL DEFAULT '',
  last_undetermined_code TEXT NOT NULL DEFAULT '',
  last_evaluated_at TEXT,
  version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
  PRIMARY KEY (tenant_id, scope_kind, scope_id, rule_id, subject_key)
);

CREATE INDEX IF NOT EXISTS idx_stf_subj_group_active
  ON pangolin_decisions_stateful_subject_states (tenant_id, scope_kind, scope_id, rule_id, group_key, state);

CREATE INDEX IF NOT EXISTS idx_stf_subj_due
  ON pangolin_decisions_stateful_subject_states (tenant_id, scope_kind, scope_id, due_at);

CREATE TABLE IF NOT EXISTS pangolin_decisions_stateful_group_states (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  rule_id TEXT NOT NULL,
  group_key TEXT NOT NULL,
  state TEXT NOT NULL,
  clear_since TEXT,
  active_count INTEGER NOT NULL DEFAULT 0,
  due_at TEXT,
  transition_seq INTEGER NOT NULL DEFAULT 0,
  last_evaluated_at TEXT,
  version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
  PRIMARY KEY (tenant_id, scope_kind, scope_id, rule_id, group_key)
);

-- +goose Down
SELECT 1;
