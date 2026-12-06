-- +goose Up
ALTER TABLE `pangolin_identity_oidc_links`
  ADD COLUMN `synced_roles_json` TEXT NOT NULL DEFAULT '[]';
-- +goose Down
SELECT 1;
