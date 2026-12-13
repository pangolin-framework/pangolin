-- +goose Up
-- link_id: immutable non-reusable identity of one external link row.
-- SQLite cannot add a table CHECK in place; DBStore rejects empty link_id.
ALTER TABLE `pangolin_identity_oidc_links`
  ADD COLUMN `link_id` TEXT NOT NULL DEFAULT '';

UPDATE `pangolin_identity_oidc_links`
SET `link_id` = 'legacy_' || lower(hex(randomblob(16)))
WHERE `link_id` = '';

CREATE UNIQUE INDEX IF NOT EXISTS `uq_identity_oidc_links_link_id`
  ON `pangolin_identity_oidc_links` (`tenant_id`, `link_id`);
-- +goose Down
SELECT 1;
