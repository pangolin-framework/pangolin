-- +goose Up
ALTER TABLE `pangolin_security_api_keys`
  ADD KEY `idx_api_keys_scope_created` (`tenant_id`, `scope_kind`, `scope_id`, `created_at` DESC, `id` ASC),
  ADD KEY `idx_api_keys_creator_created` (`tenant_id`, `scope_kind`, `scope_id`, `creator_kind`, `creator_id`, `created_at` DESC, `id` ASC);
-- +goose Down
SELECT 1;
