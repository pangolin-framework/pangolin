-- +goose Up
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
