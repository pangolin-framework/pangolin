-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_jobs_cron_owner_controls (
  schedule_name TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  paused INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (schedule_name, tenant_id, scope_kind, scope_id)
);
CREATE TABLE IF NOT EXISTS pangolin_jobs_cron_manual_triggers (
  id TEXT PRIMARY KEY,
  schedule_name TEXT NOT NULL,
  is_global INTEGER NOT NULL DEFAULT 0,
  tenant_id TEXT NOT NULL DEFAULT '',
  scope_kind TEXT NOT NULL DEFAULT '',
  scope_id TEXT NOT NULL DEFAULT '',
  requested_by TEXT NOT NULL DEFAULT '',
  requested_at TEXT NOT NULL,
  consumed_at TEXT NULL
);
CREATE INDEX IF NOT EXISTS idx_cron_manual_triggers_pending
  ON pangolin_jobs_cron_manual_triggers (schedule_name, consumed_at, requested_at, id);
INSERT OR IGNORE INTO pangolin_jobs_cron_manual_triggers (id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_by, requested_at, consumed_at)
SELECT 'legacy:' || c.schedule_name, c.schedule_name, 1, '', '', '', c.updated_by, c.manual_trigger_at, NULL
FROM pangolin_jobs_cron_controls c
WHERE c.manual_trigger_at IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM pangolin_jobs_cron_manual_triggers t
    WHERE t.schedule_name = c.schedule_name AND t.is_global = 1 AND t.consumed_at IS NULL
  );
-- +goose Down
SELECT 1;
