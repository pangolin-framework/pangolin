-- +goose Up
DROP PROCEDURE IF EXISTS `pangolin_drop_tenant_memberships_fks`;
-- +goose StatementBegin
CREATE PROCEDURE `pangolin_drop_tenant_memberships_fks`()
BEGIN
  DECLARE v_done INT DEFAULT 0;
  DECLARE v_table VARCHAR(128);
  DECLARE v_constraint VARCHAR(128);
  DECLARE cur CURSOR FOR
    SELECT DISTINCT TABLE_NAME, CONSTRAINT_NAME
    FROM information_schema.KEY_COLUMN_USAGE
    WHERE TABLE_SCHEMA = DATABASE()
      AND REFERENCED_TABLE_SCHEMA = DATABASE()
      AND REFERENCED_TABLE_NAME = 'pangolin_security_tenant_memberships';
  DECLARE CONTINUE HANDLER FOR NOT FOUND SET v_done = 1;

  OPEN cur;
  read_loop: LOOP
    FETCH cur INTO v_table, v_constraint;
    IF v_done = 1 THEN
      LEAVE read_loop;
    END IF;
    SET @drop_fk_sql = CONCAT(
      'ALTER TABLE `',
      REPLACE(v_table, '`', '``'),
      '` DROP FOREIGN KEY `',
      REPLACE(v_constraint, '`', '``'),
      '`'
    );
    PREPARE stmt FROM @drop_fk_sql;
    EXECUTE stmt;
    DEALLOCATE PREPARE stmt;
    SET @drop_fk_sql = NULL;
  END LOOP;
  CLOSE cur;
END
-- +goose StatementEnd
CALL `pangolin_drop_tenant_memberships_fks`();
DROP PROCEDURE IF EXISTS `pangolin_drop_tenant_memberships_fks`;
ALTER TABLE `pangolin_security_tenant_memberships` CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
-- +goose Down
SELECT 1;
