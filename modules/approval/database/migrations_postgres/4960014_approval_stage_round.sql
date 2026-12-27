-- +goose Up
ALTER TABLE pangolin_approval.requests ADD COLUMN IF NOT EXISTS current_stage_round bigint NOT NULL DEFAULT 1;
ALTER TABLE pangolin_approval.tasks ADD COLUMN IF NOT EXISTS stage_round bigint NOT NULL DEFAULT 1;
CREATE INDEX IF NOT EXISTS idx_approval_tasks_stage_round
  ON pangolin_approval.tasks (tenant_id, scope_kind, scope_id, request_id, stage, stage_round);
-- +goose Down
SELECT 1;
