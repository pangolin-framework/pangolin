-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_events.queue_counters (
  queue text PRIMARY KEY CHECK (queue IN ('outbox', 'inbox')),
  used_count bigint NOT NULL DEFAULT 0 CHECK (used_count >= 0)
);
INSERT INTO pangolin_events.queue_counters(queue, used_count)
SELECT 'outbox', count(*) FROM pangolin_events.outbox
ON CONFLICT (queue) DO NOTHING;
INSERT INTO pangolin_events.queue_counters(queue, used_count)
SELECT 'inbox', count(*) FROM pangolin_events.inbox
ON CONFLICT (queue) DO NOTHING;
ALTER TABLE pangolin_events.queue_counters ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_events.queue_counters FORCE ROW LEVEL SECURITY;
CREATE POLICY queue_counters_runtime ON pangolin_events.queue_counters
  TO pangolin_app, pangolin_worker USING (true) WITH CHECK (true);
-- +goose StatementBegin
DO $$ BEGIN
 EXECUTE format('CREATE POLICY queue_counters_deployment ON pangolin_events.queue_counters TO %I USING (true) WITH CHECK (true)', current_user);
END $$;
-- +goose StatementEnd
CREATE POLICY inbox_purge ON pangolin_events.inbox
  FOR DELETE TO pangolin_worker USING (true);
GRANT SELECT, UPDATE ON pangolin_events.queue_counters TO pangolin_app, pangolin_worker;
GRANT DELETE ON pangolin_events.outbox, pangolin_events.inbox TO pangolin_worker;
-- +goose Down
SELECT 1;
