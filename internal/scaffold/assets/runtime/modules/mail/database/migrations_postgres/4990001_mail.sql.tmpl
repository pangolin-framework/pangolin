-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_mail;

CREATE TABLE IF NOT EXISTS pangolin_mail.deliveries (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  idempotency_key text NULL,
  status text NOT NULL CHECK (status IN ('queued', 'sending', 'sent', 'failed')),
  from_address text NOT NULL,
  recipients_json text NOT NULL,
  subject text NOT NULL,
  attempt_count integer NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
  last_error text NOT NULL DEFAULT '',
  job_id text NOT NULL DEFAULT '',
  created_by text NOT NULL DEFAULT '',
  version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  sent_at timestamptz NULL,
  UNIQUE (tenant_id, scope_kind, scope_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS idx_mail_deliveries_scope_created
  ON pangolin_mail.deliveries (tenant_id, scope_kind, scope_id, created_at DESC, id DESC);

GRANT USAGE ON SCHEMA pangolin_mail TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_mail.deliveries TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_mail.deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_mail.deliveries FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS mail_deliveries_app ON pangolin_mail.deliveries;
CREATE POLICY mail_deliveries_app ON pangolin_mail.deliveries TO pangolin_app
  USING (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), '') AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '') AND scope_id = COALESCE(current_setting('app.scope_id', true), ''))
  WITH CHECK (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), '') AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '') AND scope_id = COALESCE(current_setting('app.scope_id', true), ''));

DROP POLICY IF EXISTS mail_deliveries_worker ON pangolin_mail.deliveries;
CREATE POLICY mail_deliveries_worker ON pangolin_mail.deliveries TO pangolin_worker
  USING (true) WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS mail_deliveries_deployment ON pangolin_mail.deliveries';
  EXECUTE format('CREATE POLICY mail_deliveries_deployment ON pangolin_mail.deliveries TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS mail_deliveries_host ON pangolin_mail.deliveries';
    EXECUTE 'CREATE POLICY mail_deliveries_host ON pangolin_mail.deliveries TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
