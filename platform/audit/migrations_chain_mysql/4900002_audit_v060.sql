-- +goose Up
ALTER TABLE `pangolin_audit_records`
  ADD COLUMN `extra_properties` MEDIUMTEXT NULL;

CREATE TABLE IF NOT EXISTS `pangolin_audit_record_attributes` (
  `record_id` VARCHAR(160) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `attr_key` VARCHAR(128) NOT NULL,
  `attr_value` VARCHAR(255) NOT NULL,
  PRIMARY KEY (`record_id`, `attr_key`),
  KEY `idx_audit_record_attrs_lookup` (`tenant_id`, `attr_key`, `attr_value`, `record_id`),
  CONSTRAINT `fk_audit_record_attrs_record` FOREIGN KEY (`record_id`)
    REFERENCES `pangolin_audit_records` (`id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
