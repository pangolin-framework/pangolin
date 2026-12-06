-- +goose Up
DROP PROCEDURE IF EXISTS `pangolin_drop_jobs_scope_fk`;
-- +goose StatementBegin
CREATE PROCEDURE `pangolin_drop_jobs_scope_fk`()
BEGIN
  IF EXISTS (
    SELECT 1
    FROM information_schema.KEY_COLUMN_USAGE
    WHERE TABLE_SCHEMA = DATABASE()
      AND TABLE_NAME = 'pangolin_jobs_jobs'
      AND CONSTRAINT_NAME = 'fk_jobs_scope'
      AND REFERENCED_TABLE_NAME IS NOT NULL
  ) THEN
    ALTER TABLE `pangolin_jobs_jobs` DROP FOREIGN KEY `fk_jobs_scope`;
  END IF;
END
-- +goose StatementEnd
CALL `pangolin_drop_jobs_scope_fk`();
DROP PROCEDURE IF EXISTS `pangolin_drop_jobs_scope_fk`;
ALTER TABLE `pangolin_jobs_jobs`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_jobs_queue_counters`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
ALTER TABLE `pangolin_jobs_jobs`
  ADD CONSTRAINT `fk_jobs_scope`
  FOREIGN KEY (`tenant_id`, `scope_kind`, `scope_id`)
  REFERENCES `pangolin_resource_scopes` (`tenant_id`, `scope_kind`, `scope_id`);
-- +goose Down
SELECT 1;
