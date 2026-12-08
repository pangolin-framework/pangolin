-- +goose Up
ALTER TABLE `pangolin_security_api_keys`
  ADD COLUMN `revoke_reason` VARCHAR(512) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '' AFTER `revoked_at`,
  ADD KEY `idx_api_keys_creator` (`tenant_id`, `scope_kind`, `scope_id`, `creator_kind`, `creator_id`);
-- +goose Down
SELECT 1;
