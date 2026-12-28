-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_decisions_cel;
GRANT USAGE ON SCHEMA pangolin_decisions_cel TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_decisions_cel.ruleset_versions (
  tenant_id text NOT NULL,
  decision_name varchar(150) NOT NULL,
  version bigint NOT NULL CHECK (version >= 1),
  sha256 char(64) NOT NULL,
  spec_json text NOT NULL,
  published boolean NOT NULL DEFAULT false,
  created_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  published_at timestamptz,
  PRIMARY KEY (tenant_id, decision_name, version)
);

CREATE INDEX IF NOT EXISTS idx_decisions_cel_published
  ON pangolin_decisions_cel.ruleset_versions (tenant_id, decision_name)
  WHERE published = true;

CREATE TABLE IF NOT EXISTS pangolin_decisions_cel.test_cases (
  tenant_id text NOT NULL,
  decision_name varchar(150) NOT NULL,
  case_id varchar(128) NOT NULL,
  name text NOT NULL,
  input_json text NOT NULL,
  expected_output_json text NOT NULL DEFAULT '',
  expect_undetermined_code varchar(64) NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, decision_name, case_id)
);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_decisions_cel.ruleset_versions, pangolin_decisions_cel.test_cases TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_decisions_cel.ruleset_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_decisions_cel.ruleset_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY cel_versions_app_select ON pangolin_decisions_cel.ruleset_versions FOR SELECT TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) OR tenant_id = '__host__');
CREATE POLICY cel_versions_app_write ON pangolin_decisions_cel.ruleset_versions FOR INSERT TO pangolin_app
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY cel_versions_app_update ON pangolin_decisions_cel.ruleset_versions FOR UPDATE TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY cel_versions_app_delete ON pangolin_decisions_cel.ruleset_versions FOR DELETE TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY cel_versions_worker ON pangolin_decisions_cel.ruleset_versions TO pangolin_worker
  USING (true) WITH CHECK (true);

ALTER TABLE pangolin_decisions_cel.test_cases ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_decisions_cel.test_cases FORCE ROW LEVEL SECURITY;
CREATE POLICY cel_tests_app ON pangolin_decisions_cel.test_cases TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true));
CREATE POLICY cel_tests_worker ON pangolin_decisions_cel.test_cases TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
