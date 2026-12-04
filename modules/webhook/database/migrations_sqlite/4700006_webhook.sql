-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_webhook_subscriptions` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `target_url` TEXT NOT NULL,
  `events_json` TEXT NOT NULL,
  `primary_secret` TEXT NOT NULL,
  `secondary_secret` TEXT NOT NULL DEFAULT '',
  `secondary_expires_at` TEXT NULL,
  `active` INTEGER NOT NULL DEFAULT 1,
  `disabled_reason` TEXT NOT NULL DEFAULT '',
  `consecutive_failures` INTEGER NOT NULL DEFAULT 0,
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_webhook_subs_tenant`
  ON `pangolin_webhook_subscriptions` (`tenant_id`, `active`);

CREATE TABLE IF NOT EXISTS `pangolin_webhook_deliveries` (
  `id` TEXT PRIMARY KEY,
  `subscription_id` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `event_name` TEXT NOT NULL,
  `payload_json` TEXT NOT NULL,
  `status` TEXT NOT NULL CHECK (`status` IN ('pending', 'succeeded', 'dead')),
  `attempts` INTEGER NOT NULL DEFAULT 0,
  `next_attempt_at` TEXT NOT NULL,
  `last_http_status` INTEGER NOT NULL DEFAULT 0,
  `last_error` TEXT NOT NULL DEFAULT '',
  `created_at` TEXT NOT NULL,
  `completed_at` TEXT NULL
);

CREATE INDEX IF NOT EXISTS `idx_webhook_del_due`
  ON `pangolin_webhook_deliveries` (`status`, `next_attempt_at`);
-- +goose Down
SELECT 1;
