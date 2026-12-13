-- +goose Up
-- link_id: immutable non-reusable identity of one external link row.
-- MySQL DDL commits implicitly, so every step is idempotent and retryable.
SET @oidc_link_ddl := IF(
  (SELECT COUNT(*) FROM information_schema.COLUMNS
   WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'pangolin_identity_oidc_links' AND COLUMN_NAME = 'link_id') = 0,
  'ALTER TABLE `pangolin_identity_oidc_links` ADD COLUMN `link_id` VARCHAR(64) NOT NULL DEFAULT ''''',
  'SELECT 1');
PREPARE oidc_link_stmt FROM @oidc_link_ddl;
EXECUTE oidc_link_stmt;
DEALLOCATE PREPARE oidc_link_stmt;

UPDATE `pangolin_identity_oidc_links`
SET `link_id` = CONCAT('legacy_', REPLACE(UUID(), '-', ''))
WHERE `link_id` = '';

SET @oidc_link_ddl := IF(
  (SELECT COUNT(*) FROM information_schema.TABLE_CONSTRAINTS
   WHERE CONSTRAINT_SCHEMA = DATABASE() AND TABLE_NAME = 'pangolin_identity_oidc_links' AND CONSTRAINT_NAME = 'chk_oidc_link_id') = 0,
  'ALTER TABLE `pangolin_identity_oidc_links` ADD CONSTRAINT `chk_oidc_link_id` CHECK (`link_id` <> '''')',
  'SELECT 1');
PREPARE oidc_link_stmt FROM @oidc_link_ddl;
EXECUTE oidc_link_stmt;
DEALLOCATE PREPARE oidc_link_stmt;

SET @oidc_link_ddl := IF(
  (SELECT COUNT(*) FROM information_schema.STATISTICS
   WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'pangolin_identity_oidc_links' AND INDEX_NAME = 'uq_identity_oidc_links_link_id') = 0,
  'CREATE UNIQUE INDEX `uq_identity_oidc_links_link_id` ON `pangolin_identity_oidc_links` (`tenant_id`, `link_id`)',
  'SELECT 1');
PREPARE oidc_link_stmt FROM @oidc_link_ddl;
EXECUTE oidc_link_stmt;
DEALLOCATE PREPARE oidc_link_stmt;
-- +goose Down
SELECT 1;
