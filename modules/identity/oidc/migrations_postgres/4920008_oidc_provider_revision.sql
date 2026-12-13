-- +goose Up
-- revision: optimistic-concurrency token of the whole provider configuration.
-- incarnation: random identity of one provider row; never reused after delete.
ALTER TABLE pangolin_identity.oidc_providers
  ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
  ADD COLUMN IF NOT EXISTS incarnation text NOT NULL DEFAULT '';

UPDATE pangolin_identity.oidc_providers
SET incarnation = replace(gen_random_uuid()::text, '-', '')
WHERE incarnation = '';

ALTER TABLE pangolin_identity.oidc_providers
  DROP CONSTRAINT IF EXISTS chk_oidc_provider_incarnation;
ALTER TABLE pangolin_identity.oidc_providers
  ADD CONSTRAINT chk_oidc_provider_incarnation CHECK (incarnation <> '');
-- +goose Down
SELECT 1;
