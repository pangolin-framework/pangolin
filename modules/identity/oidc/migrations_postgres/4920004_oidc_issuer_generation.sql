-- +goose Up
ALTER TABLE pangolin_identity.oidc_providers
  ADD COLUMN IF NOT EXISTS generation bigint NOT NULL DEFAULT 1 CHECK (generation >= 1);

ALTER TABLE pangolin_identity.oidc_links
  ADD COLUMN IF NOT EXISTS issuer_url text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS provider_generation bigint NOT NULL DEFAULT 1 CHECK (provider_generation >= 1);

UPDATE pangolin_identity.oidc_links l
SET
  issuer_url = p.issuer_url,
  provider_generation = p.generation
FROM pangolin_identity.oidc_providers p
WHERE l.tenant_id = p.tenant_id
  AND l.provider_id = p.provider_id
  AND l.issuer_url = '';

ALTER TABLE pangolin_identity.oidc_links
  DROP CONSTRAINT IF EXISTS oidc_links_pkey;

ALTER TABLE pangolin_identity.oidc_links
  ADD PRIMARY KEY (tenant_id, provider_id, provider_generation, external_subject);

CREATE INDEX IF NOT EXISTS idx_identity_oidc_links_provider_gen
  ON pangolin_identity.oidc_links (tenant_id, provider_id, provider_generation);
-- +goose Down
SELECT 1;
