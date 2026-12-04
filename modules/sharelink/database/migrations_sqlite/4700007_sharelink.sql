-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_sharelink_links` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `created_by` TEXT NOT NULL,
  `resource_type` TEXT NOT NULL,
  `resource_id` TEXT NOT NULL,
  `allowed_actions_json` TEXT NOT NULL,
  `token_hash` TEXT NOT NULL UNIQUE,
  `allow_anonymous` INTEGER NOT NULL DEFAULT 0,
  `max_uses` INTEGER NOT NULL DEFAULT 0 CHECK (`max_uses` >= 0),
  `used_count` INTEGER NOT NULL DEFAULT 0 CHECK (`used_count` >= 0),
  `expires_at` TEXT NULL,
  `revoked_at` TEXT NULL,
  `created_at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_sharelink_owner_res`
  ON `pangolin_sharelink_links` (`tenant_id`, `scope_kind`, `scope_id`, `resource_type`, `resource_id`);
-- +goose Down
SELECT 1;
