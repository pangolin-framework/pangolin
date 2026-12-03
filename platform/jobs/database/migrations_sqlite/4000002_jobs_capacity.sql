-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_jobs_queue_counters` (
  `queue` TEXT PRIMARY KEY CHECK (`queue` IN ('jobs')),
  `used_count` INTEGER NOT NULL DEFAULT 0 CHECK (`used_count` >= 0)
);
INSERT OR IGNORE INTO `pangolin_jobs_queue_counters`(`queue`, `used_count`)
SELECT 'jobs', COUNT(*) FROM `pangolin_jobs_jobs`;
-- +goose Down
SELECT 1;
