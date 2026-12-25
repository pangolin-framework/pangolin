-- +goose Up
ALTER TABLE pangolin_workflow_instances
  ADD COLUMN definition_version INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS pangolin_workflow_definitions (
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  workflow_name TEXT NOT NULL,
  version INTEGER NOT NULL CHECK (version >= 1),
  spec_json TEXT NOT NULL,
  published_by TEXT NOT NULL DEFAULT '',
  published_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, workflow_name, version)
);

-- +goose Down
SELECT 1;
