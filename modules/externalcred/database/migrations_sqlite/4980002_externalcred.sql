-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_externalcred_connections` (
  `tenant_id` TEXT NOT NULL,
  `connection_id` TEXT NOT NULL,
  `name` TEXT NOT NULL,
  `auth_type` TEXT NOT NULL CHECK (`auth_type` IN ('oauth2_pkce', 'machine_token')),
  `authorize_url` TEXT NOT NULL DEFAULT '',
  `token_url` TEXT NOT NULL DEFAULT '',
  `api_base_url` TEXT NOT NULL,
  `client_id` TEXT NOT NULL DEFAULT '',
  `client_secret_enc` TEXT NOT NULL DEFAULT '',
  `redirect_url` TEXT NOT NULL DEFAULT '',
  `default_scopes` TEXT NOT NULL DEFAULT '',
  `allow_private_net` INTEGER NOT NULL DEFAULT 0 CHECK (`allow_private_net` IN (0, 1)),
  `ca_pem` TEXT NOT NULL DEFAULT '',
  `enabled` INTEGER NOT NULL DEFAULT 1 CHECK (`enabled` IN (0, 1)),
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `connection_id`)
);

CREATE TABLE IF NOT EXISTS `pangolin_externalcred_principal_tokens` (
  `tenant_id` TEXT NOT NULL,
  `connection_id` TEXT NOT NULL,
  `principal_kind` TEXT NOT NULL CHECK (`principal_kind` IN ('user', 'service')),
  `principal_id` TEXT NOT NULL,
  `external_account_id` TEXT NOT NULL DEFAULT '',
  `access_token_enc` TEXT NOT NULL,
  `refresh_token_enc` TEXT NOT NULL DEFAULT '',
  `token_type` TEXT NOT NULL DEFAULT 'Bearer',
  `scopes` TEXT NOT NULL DEFAULT '',
  `expires_at` TEXT NULL,
  `state` TEXT NOT NULL DEFAULT 'active' CHECK (`state` IN ('active', 'revoked', 'expired')),
  `version` INTEGER NOT NULL DEFAULT 1 CHECK (`version` >= 1),
  `created_at` TEXT NOT NULL,
  `updated_at` TEXT NOT NULL,
  PRIMARY KEY (`tenant_id`, `connection_id`, `principal_kind`, `principal_id`),
  FOREIGN KEY (`tenant_id`, `connection_id`)
    REFERENCES `pangolin_externalcred_connections` (`tenant_id`, `connection_id`)
    ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS `idx_externalcred_tokens_principal`
  ON `pangolin_externalcred_principal_tokens` (`tenant_id`, `principal_kind`, `principal_id`, `state`);
-- +goose Down
SELECT 1;
