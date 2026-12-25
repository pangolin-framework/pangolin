-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_jobs_cron_controls (
  schedule_name TEXT PRIMARY KEY,
  paused INTEGER NOT NULL DEFAULT 0,
  manual_trigger_at TEXT NULL,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);
-- +goose Down
SELECT 1;
