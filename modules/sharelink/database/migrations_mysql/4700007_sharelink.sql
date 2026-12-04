-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_sharelink_links` (
  `id` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `scope_kind` VARCHAR(64) NOT NULL,
  `scope_id` VARCHAR(128) NOT NULL,
  `created_by` VARCHAR(128) NOT NULL,
  `resource_type` VARCHAR(128) NOT NULL,
  `resource_id` VARCHAR(191) NOT NULL,
  `allowed_actions_json` TEXT NOT NULL,
  `token_hash` VARCHAR(128) NOT NULL,
  `allow_anonymous` TINYINT(1) NOT NULL DEFAULT 0,
  `max_uses` BIGINT NOT NULL DEFAULT 0,
  `used_count` BIGINT NOT NULL DEFAULT 0,
  `expires_at` DATETIME(6) NULL,
  `revoked_at` DATETIME(6) NULL,
  `created_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `uq_sharelink_token_hash` (`token_hash`),
  KEY `idx_sharelink_owner_res` (`tenant_id`, `scope_kind`, `scope_id`, `resource_type`, `resource_id`),
  CONSTRAINT `chk_sharelink_max` CHECK (`max_uses` >= 0),
  CONSTRAINT `chk_sharelink_used` CHECK (`used_count` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- +goose Down
SELECT 1;
