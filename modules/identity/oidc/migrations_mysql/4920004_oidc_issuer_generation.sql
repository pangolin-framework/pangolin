-- +goose Up
ALTER TABLE `pangolin_identity_oidc_providers`
  ADD COLUMN `generation` BIGINT NOT NULL DEFAULT 1,
  ADD CONSTRAINT `chk_oidc_provider_generation` CHECK (`generation` >= 1);

ALTER TABLE `pangolin_identity_oidc_links`
  ADD COLUMN `issuer_url` VARCHAR(512) NOT NULL DEFAULT '',
  ADD COLUMN `provider_generation` BIGINT NOT NULL DEFAULT 1,
  ADD CONSTRAINT `chk_oidc_link_generation` CHECK (`provider_generation` >= 1);

UPDATE `pangolin_identity_oidc_links` l
INNER JOIN `pangolin_identity_oidc_providers` p
  ON l.`tenant_id` = p.`tenant_id` AND l.`provider_id` = p.`provider_id`
SET
  l.`issuer_url` = p.`issuer_url`,
  l.`provider_generation` = p.`generation`
WHERE l.`issuer_url` = '';

ALTER TABLE `pangolin_identity_oidc_links`
  ADD KEY `idx_identity_oidc_links_provider_gen` (`tenant_id`, `provider_id`, `provider_generation`);

ALTER TABLE `pangolin_identity_oidc_links`
  DROP PRIMARY KEY,
  ADD PRIMARY KEY (`tenant_id`, `provider_id`, `provider_generation`, `external_subject`);
-- +goose Down
SELECT 1;
