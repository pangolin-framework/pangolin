-- +goose Up
CREATE SCHEMA IF NOT EXISTS pangolin_pubkeyauth;

CREATE TABLE IF NOT EXISTS pangolin_pubkeyauth.enrollments (
  handle text PRIMARY KEY,
  tenant_id text NOT NULL,
  public_key_b64 text NOT NULL,
  fingerprint text NOT NULL,
  hostname text NOT NULL DEFAULT '',
  label text NOT NULL DEFAULT '',
  registered_from text NOT NULL DEFAULT '',
  registered_from_trusted boolean NOT NULL DEFAULT false,
  login_url text NOT NULL,
  status text NOT NULL CHECK (status IN ('pending', 'awaiting_confirmation', 'approved', 'rejected')),
  confirm_code_hash text NOT NULL DEFAULT '',
  failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
  approved_scope_kind text NOT NULL DEFAULT '',
  approved_scope_id text NOT NULL DEFAULT '',
  approved_owner_kind text NOT NULL DEFAULT '',
  approved_owner_id text NOT NULL DEFAULT '',
  approved_label text NOT NULL DEFAULT '',
  key_id text NOT NULL DEFAULT '',
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_pubkeyauth.keys (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  scope_kind text NOT NULL,
  scope_id text NOT NULL,
  owner_kind text NOT NULL,
  owner_id text NOT NULL,
  hostname text NOT NULL DEFAULT '',
  label text NOT NULL DEFAULT '',
  public_key_b64 text NOT NULL,
  fingerprint text NOT NULL,
  registered_from text NOT NULL DEFAULT '',
  registered_from_trusted boolean NOT NULL DEFAULT false,
  revoked boolean NOT NULL DEFAULT false,
  last_used_at timestamptz NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_pubkeyauth_keys_owner
  ON pangolin_pubkeyauth.keys (tenant_id, scope_kind, scope_id, owner_kind, owner_id);

CREATE TABLE IF NOT EXISTS pangolin_pubkeyauth.challenges (
  key_id text NOT NULL,
  nonce text NOT NULL,
  expires_at timestamptz NOT NULL,
  used boolean NOT NULL DEFAULT false,
  PRIMARY KEY (key_id, nonce),
  FOREIGN KEY (key_id) REFERENCES pangolin_pubkeyauth.keys (id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_pubkeyauth_challenges_expires
  ON pangolin_pubkeyauth.challenges (expires_at);

GRANT USAGE ON SCHEMA pangolin_pubkeyauth TO pangolin_app, pangolin_worker;
GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_pubkeyauth.enrollments,
  pangolin_pubkeyauth.keys,
  pangolin_pubkeyauth.challenges
TO pangolin_app, pangolin_worker;

ALTER TABLE pangolin_pubkeyauth.enrollments ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_pubkeyauth.enrollments FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS pubkeyauth_enrollments_app ON pangolin_pubkeyauth.enrollments;
CREATE POLICY pubkeyauth_enrollments_app ON pangolin_pubkeyauth.enrollments TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS pubkeyauth_enrollments_worker ON pangolin_pubkeyauth.enrollments;
CREATE POLICY pubkeyauth_enrollments_worker ON pangolin_pubkeyauth.enrollments TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_pubkeyauth.keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_pubkeyauth.keys FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS pubkeyauth_keys_app ON pangolin_pubkeyauth.keys;
CREATE POLICY pubkeyauth_keys_app ON pangolin_pubkeyauth.keys TO pangolin_app
  USING (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true))
  WITH CHECK (COALESCE(current_setting('app.tenant_id', true), '') = '' OR tenant_id = current_setting('app.tenant_id', true));
DROP POLICY IF EXISTS pubkeyauth_keys_worker ON pangolin_pubkeyauth.keys;
CREATE POLICY pubkeyauth_keys_worker ON pangolin_pubkeyauth.keys TO pangolin_worker
  USING (true)
  WITH CHECK (true);

ALTER TABLE pangolin_pubkeyauth.challenges ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_pubkeyauth.challenges FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS pubkeyauth_challenges_app ON pangolin_pubkeyauth.challenges;
CREATE POLICY pubkeyauth_challenges_app ON pangolin_pubkeyauth.challenges TO pangolin_app
  USING (
    COALESCE(current_setting('app.tenant_id', true), '') = ''
    OR EXISTS (
      SELECT 1 FROM pangolin_pubkeyauth.keys k
      WHERE k.id = key_id AND k.tenant_id = current_setting('app.tenant_id', true)
    )
  )
  WITH CHECK (
    COALESCE(current_setting('app.tenant_id', true), '') = ''
    OR EXISTS (
      SELECT 1 FROM pangolin_pubkeyauth.keys k
      WHERE k.id = key_id AND k.tenant_id = current_setting('app.tenant_id', true)
    )
  );
DROP POLICY IF EXISTS pubkeyauth_challenges_worker ON pangolin_pubkeyauth.challenges;
CREATE POLICY pubkeyauth_challenges_worker ON pangolin_pubkeyauth.challenges TO pangolin_worker
  USING (true)
  WITH CHECK (true);

-- +goose StatementBegin
DO $$ BEGIN
  EXECUTE 'DROP POLICY IF EXISTS pubkeyauth_enrollments_deployment ON pangolin_pubkeyauth.enrollments';
  EXECUTE format('CREATE POLICY pubkeyauth_enrollments_deployment ON pangolin_pubkeyauth.enrollments TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS pubkeyauth_keys_deployment ON pangolin_pubkeyauth.keys';
  EXECUTE format('CREATE POLICY pubkeyauth_keys_deployment ON pangolin_pubkeyauth.keys TO %I USING (true) WITH CHECK (true)', current_user);
  EXECUTE 'DROP POLICY IF EXISTS pubkeyauth_challenges_deployment ON pangolin_pubkeyauth.challenges';
  EXECUTE format('CREATE POLICY pubkeyauth_challenges_deployment ON pangolin_pubkeyauth.challenges TO %I USING (true) WITH CHECK (true)', current_user);
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'pangolin_host') THEN
    EXECUTE 'DROP POLICY IF EXISTS pubkeyauth_enrollments_host ON pangolin_pubkeyauth.enrollments';
    EXECUTE 'CREATE POLICY pubkeyauth_enrollments_host ON pangolin_pubkeyauth.enrollments TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS pubkeyauth_keys_host ON pangolin_pubkeyauth.keys';
    EXECUTE 'CREATE POLICY pubkeyauth_keys_host ON pangolin_pubkeyauth.keys TO pangolin_host USING (true) WITH CHECK (true)';
    EXECUTE 'DROP POLICY IF EXISTS pubkeyauth_challenges_host ON pangolin_pubkeyauth.challenges';
    EXECUTE 'CREATE POLICY pubkeyauth_challenges_host ON pangolin_pubkeyauth.challenges TO pangolin_host USING (true) WITH CHECK (true)';
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
