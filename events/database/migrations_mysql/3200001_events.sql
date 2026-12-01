-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_events_outbox` (
  `event_id` VARCHAR(160) NOT NULL PRIMARY KEY,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `envelope` LONGBLOB NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'pending',
  `lease_token` VARCHAR(160),
  `locked_by` VARCHAR(160),
  `locked_until` DATETIME(6),
  `attempts` INT NOT NULL DEFAULT 0,
  `next_attempt_at` DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  `last_error` VARCHAR(255),
  `sent_at` DATETIME(6),
  `created_at` DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  CONSTRAINT `chk_outbox_state` CHECK (`state` IN ('pending', 'processing', 'sent', 'dead'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE INDEX `outbox_due` ON `pangolin_events_outbox` (`state`, `next_attempt_at`, `created_at`);
CREATE TABLE IF NOT EXISTS `pangolin_events_inbox` (
  `consumer_group` VARCHAR(128) NOT NULL,
  `event_id` VARCHAR(160) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `envelope` LONGBLOB NOT NULL,
  `fingerprint` VARBINARY(64) NOT NULL,
  `verified_producer` VARCHAR(160) NOT NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'pending',
  `attempts` INT NOT NULL DEFAULT 0,
  `next_attempt_at` DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  `version` BIGINT NOT NULL DEFAULT 1,
  `processed_at` DATETIME(6),
  `created_at` DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (`consumer_group`, `event_id`),
  CONSTRAINT `chk_inbox_state` CHECK (`state` IN ('pending', 'processed', 'dead'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE INDEX `inbox_due` ON `pangolin_events_inbox` (`consumer_group`, `state`, `next_attempt_at`, `created_at`);
-- +goose Down
SELECT 1;
