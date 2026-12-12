-- +goose Up
-- revision: optimistic-concurrency token of the whole provider configuration.
-- incarnation: random identity of one provider row; never reused after delete.
-- SQLite cannot add a table CHECK in place; DBStore rejects empty incarnations.
ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `revision` INTEGER NOT NULL DEFAULT 1 CHECK (`revision` >= 1);

ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `incarnation` TEXT NOT NULL DEFAULT '';

UPDATE `pangolin_identity_oidc_providers`
SET `incarnation` = lower(hex(randomblob(16)))
WHERE `incarnation` = '';
-- +goose Down
SELECT 1;
