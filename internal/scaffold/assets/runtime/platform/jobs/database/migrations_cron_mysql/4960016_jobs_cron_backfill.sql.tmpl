-- +goose Up
ALTER TABLE pangolin_jobs_cron_manual_triggers MODIFY COLUMN id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL;
INSERT IGNORE INTO pangolin_jobs_cron_manual_triggers (id, schedule_name, is_global, tenant_id, scope_kind, scope_id, requested_by, requested_at, consumed_at)
SELECT CONCAT('legacy:', c.schedule_name), c.schedule_name, 1, '', '', '', c.updated_by, c.manual_trigger_at, NULL
FROM pangolin_jobs_cron_controls c
WHERE c.manual_trigger_at IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM pangolin_jobs_cron_manual_triggers t
    WHERE t.schedule_name = c.schedule_name AND t.is_global = 1 AND t.consumed_at IS NULL
  );
-- +goose Down
SELECT 1;
