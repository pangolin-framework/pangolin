-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_events_queue_counters` (
  `queue` TEXT PRIMARY KEY CHECK (`queue` IN ('outbox', 'inbox')),
  `used_count` INTEGER NOT NULL DEFAULT 0 CHECK (`used_count` >= 0)
);
INSERT OR IGNORE INTO `pangolin_events_queue_counters`(`queue`, `used_count`)
SELECT 'outbox', COUNT(*) FROM `pangolin_events_outbox`;
INSERT OR IGNORE INTO `pangolin_events_queue_counters`(`queue`, `used_count`)
SELECT 'inbox', COUNT(*) FROM `pangolin_events_inbox`;
-- +goose Down
SELECT 1;
