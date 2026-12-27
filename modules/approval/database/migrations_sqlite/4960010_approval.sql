-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_approval_requests (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  workflow_instance_id TEXT NOT NULL DEFAULT '',
  resource_type TEXT NOT NULL,
  resource_id TEXT NOT NULL,
  snapshot_hash TEXT NOT NULL,
  maker_kind TEXT NOT NULL,
  maker_id TEXT NOT NULL,
  current_stage TEXT NOT NULL DEFAULT '',
  quorum_mode TEXT NOT NULL DEFAULT 'any' CHECK (quorum_mode IN ('any', 'all', 'quorum')),
  quorum_required INTEGER NOT NULL DEFAULT 1 CHECK (quorum_required >= 1),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
  version INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_approval_tasks (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  request_id TEXT NOT NULL REFERENCES pangolin_approval_requests (id) ON DELETE RESTRICT,
  stage TEXT NOT NULL,
  assignee_kind TEXT NOT NULL,
  assignee_id TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'approved', 'rejected', 'cancelled')),
  acted_by_id TEXT NOT NULL DEFAULT '',
  delegated_from_id TEXT NOT NULL DEFAULT '',
  comment TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  acted_at TEXT NULL
);

CREATE INDEX IF NOT EXISTS idx_approval_tasks_inbox
  ON pangolin_approval_tasks (tenant_id, scope_kind, scope_id, assignee_kind, assignee_id, state);

CREATE TABLE IF NOT EXISTS pangolin_approval_delegations (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  scope_kind TEXT NOT NULL,
  scope_id TEXT NOT NULL,
  delegator_id TEXT NOT NULL,
  delegatee_id TEXT NOT NULL,
  starts_at TEXT NOT NULL,
  ends_at TEXT NOT NULL,
  revoked INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);

-- +goose Down
SELECT 1;
