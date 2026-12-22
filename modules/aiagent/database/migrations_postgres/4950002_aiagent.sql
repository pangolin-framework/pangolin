-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_aiagent;

CREATE TABLE IF NOT EXISTS pangolin_aiagent.conversations (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  principal_kind text NOT NULL,
  principal_id text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  conversation_id text NOT NULL,
  revision bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, workspace_id, conversation_id)
);

CREATE TABLE IF NOT EXISTS pangolin_aiagent.messages (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  principal_kind text NOT NULL,
  principal_id text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  conversation_id text NOT NULL,
  seq bigint NOT NULL,
  message_json text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, workspace_id, conversation_id, seq)
);

CREATE TABLE IF NOT EXISTS pangolin_aiagent.runs (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  run_id text NOT NULL,
  conversation_id text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  principal_kind text NOT NULL,
  principal_id text NOT NULL,
  provider text NOT NULL,
  model text NOT NULL,
  auth_revision text NOT NULL DEFAULT '',
  policy_version text NOT NULL DEFAULT '',
  status text NOT NULL,
  step_count integer NOT NULL DEFAULT 0,
  tool_call_count integer NOT NULL DEFAULT 0,
  usage_json text NOT NULL DEFAULT '{}',
  claim_token text NOT NULL DEFAULT '',
  final_text text NOT NULL DEFAULT '',
  last_error_code text NOT NULL DEFAULT '',
  revision bigint NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, run_id)
);

CREATE TABLE IF NOT EXISTS pangolin_aiagent.tool_calls (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  run_id text NOT NULL,
  call_id text NOT NULL,
  seq integer NOT NULL,
  tool_name text NOT NULL,
  arguments_json text NOT NULL DEFAULT '{}',
  status text NOT NULL,
  approval_id text NOT NULL DEFAULT '',
  result_text text NOT NULL DEFAULT '',
  is_error boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, run_id, call_id)
);

CREATE TABLE IF NOT EXISTS pangolin_aiagent.provider_contexts (
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  principal_kind text NOT NULL,
  principal_id text NOT NULL,
  workspace_id text NOT NULL DEFAULT '',
  conversation_id text NOT NULL,
  provider text NOT NULL,
  model text NOT NULL,
  auth_revision text NOT NULL,
  policy_version text NOT NULL,
  context_revision bigint NOT NULL DEFAULT 1,
  opaque_context bytea NOT NULL,
  compacted_at timestamptz NULL,
  revision bigint NOT NULL DEFAULT 1,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, scope_kind, scope_id, principal_kind, principal_id, workspace_id, conversation_id)
);

ALTER TABLE pangolin_aiagent.conversations ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiagent.conversations FORCE ROW LEVEL SECURITY;
CREATE POLICY aiagent_conversations_app ON pangolin_aiagent.conversations TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY aiagent_conversations_worker ON pangolin_aiagent.conversations TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_aiagent.messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiagent.messages FORCE ROW LEVEL SECURITY;
CREATE POLICY aiagent_messages_app ON pangolin_aiagent.messages TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY aiagent_messages_worker ON pangolin_aiagent.messages TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_aiagent.runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiagent.runs FORCE ROW LEVEL SECURITY;
CREATE POLICY aiagent_runs_app ON pangolin_aiagent.runs TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY aiagent_runs_worker ON pangolin_aiagent.runs TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_aiagent.tool_calls ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiagent.tool_calls FORCE ROW LEVEL SECURITY;
CREATE POLICY aiagent_tool_calls_app ON pangolin_aiagent.tool_calls TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY aiagent_tool_calls_worker ON pangolin_aiagent.tool_calls TO pangolin_worker USING (true) WITH CHECK (true);

ALTER TABLE pangolin_aiagent.provider_contexts ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_aiagent.provider_contexts FORCE ROW LEVEL SECURITY;
CREATE POLICY aiagent_provider_contexts_app ON pangolin_aiagent.provider_contexts TO pangolin_app
  USING (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true))
  WITH CHECK (tenant_id = current_setting('app.tenant_id', true) AND scope_kind = current_setting('app.scope_kind', true) AND scope_id = current_setting('app.scope_id', true));
CREATE POLICY aiagent_provider_contexts_worker ON pangolin_aiagent.provider_contexts TO pangolin_worker USING (true) WITH CHECK (true);

GRANT USAGE ON SCHEMA pangolin_aiagent TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_aiagent.conversations, pangolin_aiagent.messages, pangolin_aiagent.runs, pangolin_aiagent.tool_calls, pangolin_aiagent.provider_contexts TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
