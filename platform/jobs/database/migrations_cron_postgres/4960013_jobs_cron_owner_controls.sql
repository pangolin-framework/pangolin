-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_jobs.cron_owner_controls (
  schedule_name text NOT NULL,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  paused boolean NOT NULL DEFAULT false,
  updated_by text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (schedule_name, tenant_id, scope_kind, scope_id)
);
CREATE TABLE IF NOT EXISTS pangolin_jobs.cron_manual_triggers (
  id text PRIMARY KEY,
  schedule_name text NOT NULL,
  is_global boolean NOT NULL DEFAULT false,
  tenant_id text NOT NULL DEFAULT '',
  scope_kind text NOT NULL DEFAULT '',
  scope_id text NOT NULL DEFAULT '',
  requested_by text NOT NULL DEFAULT '',
  requested_at timestamptz NOT NULL,
  consumed_at timestamptz NULL
);
CREATE INDEX IF NOT EXISTS idx_cron_manual_triggers_pending
  ON pangolin_jobs.cron_manual_triggers (schedule_name, consumed_at, requested_at, id);
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_jobs.cron_owner_controls, pangolin_jobs.cron_manual_triggers TO pangolin_app, pangolin_worker;
INSERT INTO pangolin_jobs.cron_manual_triggers (id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_by, requested_at, consumed_at)
SELECT 'legacy:' || c.schedule_name, c.schedule_name, true, '', '', '', c.updated_by, c.manual_trigger_at, NULL
FROM pangolin_jobs.cron_controls c
WHERE c.manual_trigger_at IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM pangolin_jobs.cron_manual_triggers t
    WHERE t.schedule_name = c.schedule_name AND t.is_global = true AND t.consumed_at IS NULL
  )
ON CONFLICT (id) DO NOTHING;
-- +goose Down
SELECT 1;
