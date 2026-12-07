-- +goose Up
ALTER TABLE `pangolin_audit_records`
  ADD COLUMN `extra_properties` TEXT NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS `pangolin_audit_record_attributes` (
  `record_id` TEXT NOT NULL REFERENCES `pangolin_audit_records`(`id`) ON DELETE CASCADE,
  `tenant_id` TEXT NOT NULL,
  `attr_key` TEXT NOT NULL,
  `attr_value` TEXT NOT NULL,
  PRIMARY KEY (`record_id`, `attr_key`)
);

CREATE INDEX IF NOT EXISTS `idx_audit_record_attrs_lookup`
  ON `pangolin_audit_record_attributes` (`tenant_id`, `attr_key`, `attr_value`, `record_id`);
-- +goose Down
SELECT 1;
