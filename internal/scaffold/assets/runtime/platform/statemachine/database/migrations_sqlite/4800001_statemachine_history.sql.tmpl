-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_statemachine_history` (
  `id` TEXT PRIMARY KEY,
  `tenant_id` TEXT NOT NULL,
  `scope_kind` TEXT NOT NULL,
  `scope_id` TEXT NOT NULL,
  `machine_name` TEXT NOT NULL,
  `entity_type` TEXT NOT NULL,
  `entity_id` TEXT NOT NULL,
  `from_state` TEXT NOT NULL,
  `to_state` TEXT NOT NULL,
  `trigger` TEXT NOT NULL,
  `actor_kind` TEXT NOT NULL,
  `actor_id` TEXT NOT NULL,
  `reason` TEXT NOT NULL DEFAULT '',
  `at` TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS `idx_statemachine_history_entity`
  ON `pangolin_statemachine_history` (`tenant_id`, `scope_kind`, `scope_id`, `entity_type`, `entity_id`, `at`);
-- +goose Down
SELECT 1;
