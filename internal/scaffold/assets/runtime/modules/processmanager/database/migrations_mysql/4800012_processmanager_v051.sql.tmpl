-- +goose Up
ALTER TABLE `pangolin_processmanager_instances`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;

ALTER TABLE `pangolin_processmanager_instances`
  DROP INDEX `uq_pm_tenant_type_corr`,
  DROP INDEX `idx_pm_instances_state`,
  ADD UNIQUE KEY `uq_pm_owner_type_corr` (`tenant_id`, `scope_kind`, `scope_id`, `process_type`, `correlation_id`),
  ADD KEY `idx_pm_instances_state` (`tenant_id`, `scope_kind`, `scope_id`, `process_type`, `state`);
-- +goose Down
SELECT 1;
