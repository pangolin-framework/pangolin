-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_approval_requests (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  workflow_instance_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  resource_type VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  resource_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  snapshot_hash VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  maker_kind VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  maker_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  current_stage VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  quorum_mode VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'any',
  quorum_required INT NOT NULL DEFAULT 1,
  status VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'pending',
  version BIGINT NOT NULL DEFAULT 1,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_approval_tasks (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  request_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  stage VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  assignee_kind VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  assignee_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  state VARCHAR(16) COLLATE utf8mb4_bin NOT NULL DEFAULT 'pending',
  acted_by_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  delegated_from_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  comment VARCHAR(500) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL,
  acted_at DATETIME(6) NULL,
  PRIMARY KEY (id),
  KEY idx_approval_tasks_inbox (tenant_id, scope_kind, scope_id, assignee_kind, assignee_id, state),
  CONSTRAINT fk_approval_task_req FOREIGN KEY (request_id) REFERENCES pangolin_approval_requests (id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS pangolin_approval_delegations (
  id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  tenant_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  scope_kind VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
  scope_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  delegator_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  delegatee_id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL,
  starts_at DATETIME(6) NOT NULL,
  ends_at DATETIME(6) NOT NULL,
  revoked TINYINT(1) NOT NULL DEFAULT 0,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

-- +goose Down
SELECT 1;
