-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_jobs;

CREATE TABLE IF NOT EXISTS pangolin_jobs.cron_states (
  schedule_name text NOT NULL,
  tenant_id text NOT NULL,
  last_fired_at timestamptz NOT NULL,
  PRIMARY KEY (schedule_name, tenant_id)
);

CREATE TABLE IF NOT EXISTS pangolin_jobs.cron_dispatches (
  dispatch_key text PRIMARY KEY,
  schedule_name text NOT NULL,
  tenant_id text NOT NULL,
  fired_at timestamptz NOT NULL
);

GRANT USAGE ON SCHEMA pangolin_jobs TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_jobs.cron_states, pangolin_jobs.cron_dispatches TO pangolin_worker;
-- +goose Down
SELECT 1;
