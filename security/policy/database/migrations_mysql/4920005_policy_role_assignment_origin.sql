-- +goose Up
ALTER TABLE `pangolin_security_role_assignments`
  ADD COLUMN `origin` VARCHAR(128) NOT NULL DEFAULT 'manual',
  DROP PRIMARY KEY,
  ADD PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `role_id`, `origin`),
  ADD KEY `idx_role_assignments_origin` (`tenant_id`, `scope_kind`, `scope_id`, `principal_kind`, `principal_id`, `origin`);
-- +goose Down
SELECT 1;
