-- +goose Up
CREATE INDEX IF NOT EXISTS `idx_api_keys_scope_created`
  ON `pangolin_security_api_keys` (`tenant_id`, `scope_kind`, `scope_id`, `created_at` DESC, `id` ASC);
CREATE INDEX IF NOT EXISTS `idx_api_keys_creator_created`
  ON `pangolin_security_api_keys` (`tenant_id`, `scope_kind`, `scope_id`, `creator_kind`, `creator_id`, `created_at` DESC, `id` ASC);
-- +goose Down
SELECT 1;
