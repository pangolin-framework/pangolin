-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_definitions_entries` (
  `service_namespace` TEXT NOT NULL,
  `kind` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `content_hash` TEXT NOT NULL,
  `payload_json` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`service_namespace`, `kind`, `name`)
);

CREATE INDEX IF NOT EXISTS `idx_definitions_kind`
  ON `pangolin_definitions_entries` (`kind`, `name`);
-- +goose Down
SELECT 1;
