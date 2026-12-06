-- +goose Up
ALTER TABLE `pangolin_security_role_assignments`
  DROP FOREIGN KEY `fk_role_assignments_role`;

ALTER TABLE `pangolin_security_roles`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_security_role_assignments`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_security_permission_grants`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

ALTER TABLE `pangolin_security_role_assignments`
  ADD CONSTRAINT `fk_role_assignments_role` FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`, `role_id`)
    REFERENCES `pangolin_security_roles` (`tenant_id`, `scope_kind`, `scope_id`, `role_id`);
-- +goose Down
SELECT 1;
