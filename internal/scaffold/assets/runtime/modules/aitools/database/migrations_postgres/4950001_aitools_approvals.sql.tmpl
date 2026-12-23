-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_aitools;

CREATE TABLE IF NOT EXISTS pangolin_aitools.approvals (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  approval_id text NOT NULL,
  parent_approval_id text NOT NULL DEFAULT '',
  initiator_kind text NOT NULL,
  initiator_id text NOT NULL,
  actor_kind text NOT NULL DEFAULT '',
  actor_id text NOT NULL DEFAULT '',
  auth_source_json text NOT NULL DEFAULT '{}',
  workspace_id text NOT NULL DEFAULT '',
  run_id text NOT NULL DEFAULT '',
  call_id text NOT NULL DEFAULT '',
  tool_source text NOT NULL,
  tool_name text NOT NULL,
  tool_version text NOT NULL,
  schema_hash text NOT NULL,
  args_digest text NOT NULL,
  encrypted_args bytea NOT NULL,
  idempotency_op text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL DEFAULT '',
  status text NOT NULL,
  expires_at timestamptz NULL,
  decided_by_kind text NOT NULL DEFAULT '',
  decided_by_id text NOT NULL DEFAULT '',
  decided_at timestamptz NULL,
  decision_reason text NOT NULL DEFAULT '',
  claim_token text NOT NULL DEFAULT '',
  revision bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, approval_id)
);

CREATE INDEX IF NOT EXISTS idx_aitools_approvals_status_exp
  ON pangolin_aitools.approvals (tenant_id, scope_kind, scope_id, status, expires_at);

CREATE INDEX IF NOT EXISTS idx_aitools_approvals_run
  ON pangolin_aitools.approvals (tenant_id, scope_kind, scope_id, run_id);

ALTER TABLE pangolin_aitools.approvals ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aitools.approvals FORCE ROW LEVEL SECURITY;

CREATE POLICY aitools_approvals_app ON pangolin_aitools.approvals TO pangolin_app
  USING (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  )
  WITH CHECK (
    tenant_id = current_setting('app.tenant_id', true)
    AND scope_kind = current_setting('app.scope_kind', true)
    AND scope_id = current_setting('app.scope_id', true)
  );

CREATE POLICY aitools_approvals_worker ON pangolin_aitools.approvals TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_aitools TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_aitools.approvals TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
