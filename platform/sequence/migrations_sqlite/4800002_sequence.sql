-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_sequence_sequences` (
  `tenant_id` TEXT NOT NULL DEFAULT '',
  `name` TEXT NOT NULL,
  `period` TEXT NOT NULL DEFAULT '',
  `value` INTEGER NOT NULL DEFAULT 0 CHECK (`value` >= 0),
  PRIMARY KEY (`tenant_id`, `name`, `period`)
);
-- +goose Down
SELECT 1;
