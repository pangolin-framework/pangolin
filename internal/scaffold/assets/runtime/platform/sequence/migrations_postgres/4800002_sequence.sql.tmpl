-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_sequence;

CREATE TABLE IF NOT EXISTS pangolin_sequence.sequences (
  tenant_id text NOT NULL DEFAULT '',
  name text NOT NULL,
  period text NOT NULL DEFAULT '',
  value bigint NOT NULL DEFAULT 0 CHECK (value >= 0),
  PRIMARY KEY (tenant_id, name, period)
);

ALTER TABLE pangolin_sequence.sequences ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_sequence.sequences FORCE ROW LEVEL SECURITY;
CREATE POLICY sequence_owner ON pangolin_sequence.sequences TO pangolin_app
  USING (tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  WITH CHECK (tenant_id = COALESCE(current_setting('app.tenant_id', true), ''));
CREATE POLICY sequence_worker ON pangolin_sequence.sequences TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_sequence TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_sequence.sequences TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
