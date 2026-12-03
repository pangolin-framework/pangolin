-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_jobs_queue_counters` (
  `queue` VARCHAR(32) NOT NULL,
  `used_count` BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (`queue`),
  CONSTRAINT `chk_jobs_counter_queue` CHECK (`queue` IN ('jobs')),
  CONSTRAINT `chk_jobs_counter_nonneg` CHECK (`used_count` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
INSERT IGNORE INTO `pangolin_jobs_queue_counters`(`queue`, `used_count`)
SELECT 'jobs', COUNT(*) FROM `pangolin_jobs_jobs`;
-- +goose Down
SELECT 1;
