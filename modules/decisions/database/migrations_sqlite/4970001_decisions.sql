-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_decisions_decision_logs (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  decision_id TEXT NOT NULL CHECK (length(decision_id) > 0 AND length(decision_id) <= 128),
  parent_decision_id TEXT NOT NULL DEFAULT '',
  decision_name TEXT NOT NULL CHECK (length(decision_name) > 0 AND length(decision_name) <= 150),
  provider TEXT NOT NULL DEFAULT '',
  model_version TEXT NOT NULL DEFAULT '',
  resolution_source TEXT NOT NULL DEFAULT '',
  determined INTEGER NOT NULL,
  confidence REAL,
  undetermined_code TEXT NOT NULL DEFAULT '',
  undetermined_message TEXT NOT NULL DEFAULT '',
  input_redacted TEXT,
  output_redacted TEXT,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, decision_id)
);

CREATE INDEX IF NOT EXISTS idx_decisions_logs_lookup
  ON pangolin_decisions_decision_logs (tenant_id, scope_kind, scope_id, decision_name, created_at);

-- +goose Down
SELECT 1;
