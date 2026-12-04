-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_jobs_cron_states` (
  `schedule_name` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `last_fired_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`schedule_name`, `tenant_id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_jobs_cron_dispatches` (
  `dispatch_key` VARCHAR(255) NOT NULL,
  `schedule_name` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `fired_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`dispatch_key`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
