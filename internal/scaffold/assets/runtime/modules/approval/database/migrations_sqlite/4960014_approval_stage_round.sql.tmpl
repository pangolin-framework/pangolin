-- +goose Up
ALTER TABLE pangolin_approval_requests ADD COLUMN current_stage_round INTEGER NOT NULL DEFAULT 1;
ALTER TABLE pangolin_approval_tasks ADD COLUMN stage_round INTEGER NOT NULL DEFAULT 1;
CREATE INDEX IF NOT EXISTS idx_approval_tasks_stage_round
  ON pangolin_approval_tasks (tenant_id, scope_kind, scope_id, request_id, stage, stage_round);
-- +goose Down
SELECT 1;
