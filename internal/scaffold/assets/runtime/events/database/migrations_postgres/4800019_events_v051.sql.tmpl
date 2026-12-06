-- +goose Up
-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS outbox_deployment_read ON pangolin_events.outbox';
  EXECUTE format('CREATE POLICY outbox_deployment_read ON pangolin_events.outbox FOR SELECT TO %I USING (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS inbox_deployment_read ON pangolin_events.inbox';
  EXECUTE format('CREATE POLICY inbox_deployment_read ON pangolin_events.inbox FOR SELECT TO %I USING (true)', current_user);
END $$;
-- +goose StatementEnd
INSERT INTO pangolin_events.queue_counters(queue, used_count)
SELECT 'outbox', count(*) FROM pangolin_events.outbox
ON CONFLICT (queue) DO UPDATE SET used_count = EXCLUDED.used_count;
INSERT INTO pangolin_events.queue_counters(queue, used_count)
SELECT 'inbox', count(*) FROM pangolin_events.inbox
ON CONFLICT (queue) DO UPDATE SET used_count = EXCLUDED.used_count;
-- +goose Down
SELECT 1;
