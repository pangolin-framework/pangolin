-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_mailtemplate_overrides` (
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `kind` TEXT NOT NULL CHECK (`kind` IN ('template', 'layout')),
  `name` TEXT NOT NULL,
  `locale` TEXT NOT NULL,
  `subject` TEXT NOT NULL DEFAULT '',
  `html_body` TEXT NOT NULL DEFAULT '',
  `text_body` TEXT NOT NULL DEFAULT '',
  `updated_by` TEXT NOT NULL DEFAULT '',
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `scope_kind`, `scope_id`, `kind`, `name`, `locale`)
);

CREATE INDEX IF NOT EXISTS `idx_mailtemplate_overrides_lookup`
  ON `pangolin_mailtemplate_overrides` (`tenant_id`, `scope_kind`, `scope_id`, `kind`, `name`);
-- +goose Down
SELECT 1;
