-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_events_outbox` (
  `event_id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `envelope` BLOB NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'pending' CHECK (`state` IN ('pending', 'processing', 'sent', 'dead')),
  `lease_token` TEXT,
  `locked_by` TEXT,
  `locked_until` TEXT,
  `attempts` INTEGER NOT NULL DEFAULT 0,
  `next_attempt_at` TEXT NOT NULL,
  `last_error` TEXT,
  `sent_at` TEXT,
  `created_at` TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS `outbox_due` ON `pangolin_events_outbox` (`state`, `next_attempt_at`, `created_at`);
CREATE TABLE IF NOT EXISTS `pangolin_events_inbox` (
  `consumer_group` TEXT NOT NULL,
  `event_id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `envelope` BLOB NOT NULL,
  `fingerprint` BLOB NOT NULL,
  `verified_producer` TEXT NOT NULL,
  `state` TEXT NOT NULL DEFAULT 'pending' CHECK (`state` IN ('pending', 'processed', 'dead')),
  `attempts` INTEGER NOT NULL DEFAULT 0,
  `next_attempt_at` TEXT NOT NULL,
  `version` INTEGER NOT NULL DEFAULT 1,
  `processed_at` TEXT,
  `created_at` TEXT NOT NULL,
  PRIMARY KEY (`consumer_group`, `event_id`)
);
CREATE INDEX IF NOT EXISTS `inbox_due` ON `pangolin_events_inbox` (`consumer_group`, `state`, `next_attempt_at`, `created_at`);
-- +goose Down
SELECT 1;
