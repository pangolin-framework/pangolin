-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_jobs.queue_counters (
  queue text PRIMARY KEY CHECK (queue IN ('jobs')),
  used_count bigint NOT NULL DEFAULT 0 CHECK (used_count >= 0)
);
INSERT INTO pangolin_jobs.queue_counters(queue, used_count)
SELECT 'jobs', count(*) FROM pangolin_jobs.jobs
ON CONFLICT (queue) DO NOTHING;
ALTER TABLE pangolin_jobs.queue_counters ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_jobs.queue_counters FORCE ROW LEVEL SECURITY;
CREATE POLICY jobs_counters_runtime ON pangolin_jobs.queue_counters
  TO pangolin_app, pangolin_worker USING (true) WITH CHECK (true);
-- +goose StatementBegin
DO $$ BEGIN
 EXECUTE format('CREATE POLICY jobs_counters_deployment ON pangolin_jobs.queue_counters TO %I USING (true) WITH CHECK (true)', current_user);
END $$;
-- +goose StatementEnd
GRANT SELECT, UPDATE ON pangolin_jobs.queue_counters TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
