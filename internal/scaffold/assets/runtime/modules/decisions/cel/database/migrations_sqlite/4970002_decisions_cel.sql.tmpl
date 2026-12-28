-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_decisions_cel_ruleset_versions (
  tenant_id TEXT NOT NULL,
  decision_name TEXT NOT NULL CHECK (length(decision_name) > 0 AND length(decision_name) <= 150),
  version INTEGER NOT NULL CHECK (version >= 1),
  sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
  spec_json TEXT NOT NULL,
  published INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  published_at TEXT,
  PRIMARY KEY (tenant_id, decision_name, version)
);

CREATE INDEX IF NOT EXISTS idx_decisions_cel_published
  ON pangolin_decisions_cel_ruleset_versions (tenant_id, decision_name, published);

CREATE TABLE IF NOT EXISTS pangolin_decisions_cel_test_cases (
  tenant_id TEXT NOT NULL,
  decision_name TEXT NOT NULL CHECK (length(decision_name) > 0 AND length(decision_name) <= 150),
  case_id TEXT NOT NULL CHECK (length(case_id) > 0 AND length(case_id) <= 128),
  name TEXT NOT NULL,
  input_json TEXT NOT NULL,
  expected_output_json TEXT NOT NULL DEFAULT '',
  expect_undetermined_code TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, decision_name, case_id)
);

-- +goose Down
SELECT 1;
