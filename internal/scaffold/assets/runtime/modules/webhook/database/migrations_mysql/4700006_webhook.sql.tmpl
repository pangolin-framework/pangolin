-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_webhook_subscriptions` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `target_url` VARCHAR(1024) NOT NULL,
  `events_json` TEXT NOT NULL,
  `primary_secret` TEXT NOT NULL,
  `secondary_secret` TEXT NOT NULL,
  `secondary_expires_at` DATETIME(6) NULL,
  `active` TINYINT(1) NOT NULL DEFAULT 1,
  `disabled_reason` VARCHAR(128) NOT NULL DEFAULT '',
  `consecutive_failures` INT NOT NULL DEFAULT 0,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  KEY `idx_webhook_subs_tenant` (`tenant_id`, `active`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS `pangolin_webhook_deliveries` (
  `id` VARCHAR(128) NOT NULL,
  `subscription_id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `event_name` VARCHAR(191) NOT NULL,
  `payload_json` LONGTEXT NOT NULL,
  `status` VARCHAR(32) NOT NULL,
  `attempts` INT NOT NULL DEFAULT 0,
  `next_attempt_at` DATETIME(6) NOT NULL,
  `last_http_status` INT NOT NULL DEFAULT 0,
  `last_error` TEXT NOT NULL,
  `created_at` DATETIME(6) NOT NULL,
  `completed_at` DATETIME(6) NULL,
  PRIMARY KEY (`id`),
  KEY `idx_webhook_del_due` (`status`, `next_attempt_at`),
  CONSTRAINT `chk_webhook_del_status` CHECK (`status` IN ('pending', 'succeeded', 'dead'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
