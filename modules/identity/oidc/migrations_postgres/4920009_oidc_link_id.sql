-- +goose Up
-- link_id: immutable non-reusable identity of one external link row.
-- Pre-existing rows receive a unique 'legacy_' prefix so historical reconciled
-- role origins remain addressable until unbound.
ALTER TABLE pangolin_identity.oidc_links
  ADD COLUMN IF NOT EXISTS link_id text NOT NULL DEFAULT '';

UPDATE pangolin_identity.oidc_links
SET link_id = 'legacy_' || replace(gen_random_uuid()::text, '-', '')
WHERE link_id = '';

ALTER TABLE pangolin_identity.oidc_links
  DROP CONSTRAINT IF EXISTS chk_oidc_link_id;
ALTER TABLE pangolin_identity.oidc_links
  ADD CONSTRAINT chk_oidc_link_id CHECK (link_id <> '');

CREATE UNIQUE INDEX IF NOT EXISTS uq_identity_oidc_links_link_id
  ON pangolin_identity.oidc_links (tenant_id, link_id);
-- +goose Down
SELECT 1;
