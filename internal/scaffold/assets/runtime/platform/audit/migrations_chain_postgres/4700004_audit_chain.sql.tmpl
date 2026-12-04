-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_audit.chain_heads (
  tenant_id text PRIMARY KEY,
  last_seq bigint NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
  last_hash text NOT NULL,
  updated_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS pangolin_audit.chain_links (
  record_id text PRIMARY KEY REFERENCES pangolin_audit.records(id) ON DELETE CASCADE,
  tenant_id text NOT NULL,
  seq bigint NOT NULL CHECK (seq >= 1),
  prev_hash text NOT NULL,
  entry_hash text NOT NULL,
  is_boundary boolean NOT NULL DEFAULT false,
  boundary_meta text NOT NULL DEFAULT '',
  UNIQUE (tenant_id, seq)
);

CREATE INDEX IF NOT EXISTS idx_audit_chain_links_tenant_seq
  ON pangolin_audit.chain_links (tenant_id, seq);

CREATE TABLE IF NOT EXISTS pangolin_audit.archives (
  id text PRIMARY KEY,
  tenant_id text NOT NULL,
  first_seq bigint NOT NULL,
  last_seq bigint NOT NULL,
  record_count bigint NOT NULL,
  archive_sha256 text NOT NULL,
  cutoff_at timestamptz NOT NULL,
  archived_at timestamptz NOT NULL
);

GRANT SELECT, INSERT, UPDATE, DELETE ON
  pangolin_audit.chain_heads,
  pangolin_audit.chain_links,
  pangolin_audit.archives
TO pangolin_app, pangolin_worker;
GRANT DELETE ON pangolin_audit.records TO pangolin_worker;
-- +goose Down
SELECT 1;
