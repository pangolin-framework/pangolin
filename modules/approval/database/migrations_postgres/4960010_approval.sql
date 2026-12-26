-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_approval;
GRANT USAGE ON SCHEMA pangolin_approval TO pangolin_app, pangolin_worker;

CREATE TABLE IF NOT EXISTS pangolin_approval.requests (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  workflow_instance_id text NOT NULL DEFAULT '',
  resource_type text NOT NULL,
  resource_id varchar(128) NOT NULL,
  snapshot_hash varchar(64) NOT NULL,
  maker_kind text NOT NULL,
  maker_id text NOT NULL,
  current_stage text NOT NULL DEFAULT '',
  quorum_mode text NOT NULL DEFAULT 'any' CHECK (quorum_mode IN ('any', 'all', 'quorum')),
  quorum_required integer NOT NULL DEFAULT 1 CHECK (quorum_required >= 1),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
  version bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_approval.tasks (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  request_id text NOT NULL REFERENCES pangolin_approval.requests (id) ON DELETE RESTRICT,
  stage text NOT NULL,
  assignee_kind text NOT NULL,
  assignee_id text NOT NULL,
  state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'approved', 'rejected', 'cancelled')),
  acted_by_id text NOT NULL DEFAULT '',
  delegated_from_id text NOT NULL DEFAULT '',
  comment text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  acted_at timestamptz NULL
);

CREATE INDEX IF NOT EXISTS idx_approval_tasks_inbox
  ON pangolin_approval.tasks (tenant_id, scope_kind, scope_id, assignee_kind, assignee_id, state);

CREATE TABLE IF NOT EXISTS pangolin_approval.delegations (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  delegator_id text NOT NULL,
  delegatee_id text NOT NULL,
  starts_at timestamptz NOT NULL,
  ends_at timestamptz NOT NULL,
  revoked boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL
);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_approval.requests, pangolin_approval.tasks, pangolin_approval.delegations TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_approval.requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_approval.requests FORCE ROW LEVEL SECURITY;
CREATE POLICY approval_req_app ON pangolin_approval.requests TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY approval_req_worker ON pangolin_approval.requests TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_approval.tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_approval.tasks FORCE ROW LEVEL SECURITY;
CREATE POLICY approval_tasks_app ON pangolin_approval.tasks TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY approval_tasks_worker ON pangolin_approval.tasks TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_approval.delegations ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_approval.delegations FORCE ROW LEVEL SECURITY;
CREATE POLICY approval_del_app ON pangolin_approval.delegations TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY approval_del_worker ON pangolin_approval.delegations TO pangolin_worker USING (true) WITH CHECK (true);

-- +goose Down
SELECT 1;
