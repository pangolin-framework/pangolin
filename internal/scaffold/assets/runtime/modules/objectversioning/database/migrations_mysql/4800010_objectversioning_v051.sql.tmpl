-- +goose Up
ALTER TABLE `pangolin_objectversioning_versions`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_objectversioning_versions`
  DROP INDEX `uq_objver_versions_num`,
  DROP INDEX `idx_objver_versions_asof`,
  ADD UNIQUE KEY `uq_objver_versions_num` (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `number`),
  ADD KEY `idx_objver_versions_asof` (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `effective_from`);

ALTER TABLE `pangolin_objectversioning_labels`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_objectversioning_labels`
  DROP PRIMARY KEY,
  ADD PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `object_type`, `object_id`, `label`);

ALTER TABLE `pangolin_objectversioning_pins`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_objectversioning_pins`
  DROP PRIMARY KEY,
  ADD PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `version_id`, `holder`);
-- +goose Down
SELECT 1;
