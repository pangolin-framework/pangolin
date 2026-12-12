-- +goose Up
-- revision: optimistic-concurrency token of the whole provider configuration.
-- incarnation: random identity of one provider row; never reused after delete.
-- MySQL DDL commits implicitly, so every step is idempotent and a run
-- interrupted after any statement can simply be retried.
SET @oidc_ddl := IF(
  (SELECT COUNT(*) FROM information_schema.COLUMNS
   WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'pangolin_identity_oidc_providers' AND COLUMN_NAME = 'incarnation') = 0,
  'ALTER TABLE `pangolin_identity_oidc_providers` ADD COLUMN `revision` BIGINT NOT NULL DEFAULT 1, ADD COLUMN `incarnation` VARCHAR(64) NOT NULL DEFAULT '''', ADD CONSTRAINT `chk_oidc_provider_revision` CHECK (`revision` >= 1)',
  'SELECT 1');
PREPARE oidc_stmt FROM @oidc_ddl;
EXECUTE oidc_stmt;
DEALLOCATE PREPARE oidc_stmt;

UPDATE `pangolin_identity_oidc_providers`
SET `incarnation` = REPLACE(UUID(), '-', '')
WHERE `incarnation` = '';

SET @oidc_ddl := IF(
  (SELECT COUNT(*) FROM information_schema.TABLE_CONSTRAINTS
   WHERE CONSTRAINT_SCHEMA = DATABASE() AND TABLE_NAME = 'pangolin_identity_oidc_providers' AND CONSTRAINT_NAME = 'chk_oidc_provider_incarnation') = 0,
  'ALTER TABLE `pangolin_identity_oidc_providers` ADD CONSTRAINT `chk_oidc_provider_incarnation` CHECK (`incarnation` <> '''')',
  'SELECT 1');
PREPARE oidc_stmt FROM @oidc_ddl;
EXECUTE oidc_stmt;
DEALLOCATE PREPARE oidc_stmt;
-- +goose Down
SELECT 1;
