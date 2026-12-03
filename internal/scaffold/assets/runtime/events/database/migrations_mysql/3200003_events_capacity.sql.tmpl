-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_events_queue_counters` (
  `queue` VARCHAR(32) NOT NULL,
  `used_count` BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (`queue`),
  CONSTRAINT `chk_ev_counter_queue` CHECK (`queue` IN ('outbox', 'inbox')),
  CONSTRAINT `chk_ev_counter_nonneg` CHECK (`used_count` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
INSERT IGNORE INTO `pangolin_events_queue_counters`(`queue`, `used_count`)
SELECT 'outbox', COUNT(*) FROM `pangolin_events_outbox`;
INSERT IGNORE INTO `pangolin_events_queue_counters`(`queue`, `used_count`)
SELECT 'inbox', COUNT(*) FROM `pangolin_events_inbox`;
-- +goose Down
SELECT 1;
