-- +goose Up
CREATE INDEX IF NOT EXISTS `idx_api_keys_expiring_active`
  ON `pangolin_security_api_keys` (`tenant_id`, `scope_kind`, `scope_id`, `revoked_at`, `expiry_notified_at`, `expires_at`);
-- +goose Down
SELECT 1;
