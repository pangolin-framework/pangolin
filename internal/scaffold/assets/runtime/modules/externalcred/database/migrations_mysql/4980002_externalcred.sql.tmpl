-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_externalcred_connections` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `connection_id` VARCHAR(128) NOT NULL,
  `name` VARCHAR(255) NOT NULL,
  `auth_type` VARCHAR(32) NOT NULL,
  `authorize_url` TEXT NOT NULL,
  `token_url` TEXT NOT NULL,
  `api_base_url` TEXT NOT NULL,
  `client_id` VARCHAR(255) NOT NULL,
  `client_secret_enc` TEXT NOT NULL,
  `redirect_url` TEXT NOT NULL,
  `default_scopes` TEXT NOT NULL,
  `allow_private_net` TINYINT(1) NOT NULL DEFAULT 0,
  `ca_pem` TEXT NOT NULL,
  `enabled` TINYINT(1) NOT NULL DEFAULT 1,
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `connection_id`),
  CONSTRAINT `chk_extcred_conn_auth_type` CHECK (`auth_type` IN ('oauth2_pkce', 'machine_token')),
  CONSTRAINT `chk_extcred_conn_version` CHECK (`version` >= 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `pangolin_externalcred_principal_tokens` (
  `tenant_id` VARCHAR(128) NOT NULL,
  `connection_id` VARCHAR(128) NOT NULL,
  `principal_kind` VARCHAR(32) NOT NULL,
  `principal_id` VARCHAR(128) NOT NULL,
  `external_account_id` VARCHAR(255) NOT NULL,
  `access_token_enc` TEXT NOT NULL,
  `refresh_token_enc` TEXT NOT NULL,
  `token_type` VARCHAR(64) NOT NULL,
  `scopes` TEXT NOT NULL,
  `expires_at` DATETIME(6) NULL,
  `state` VARCHAR(32) NOT NULL DEFAULT 'active',
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `connection_id`, `principal_kind`, `principal_id`),
  KEY `idx_externalcred_tokens_principal` (`tenant_id`, `principal_kind`, `principal_id`, `state`),
  CONSTRAINT `chk_extcred_tok_pkind` CHECK (`principal_kind` IN ('user', 'service')),
  CONSTRAINT `chk_extcred_tok_state` CHECK (`state` IN ('active', 'revoked', 'expired')),
  CONSTRAINT `chk_extcred_tok_version` CHECK (`version` >= 1),
  CONSTRAINT `fk_extcred_tok_conn` FOREIGN KEY (`tenant_id`, `connection_id`)
    REFERENCES `pangolin_externalcred_connections` (`tenant_id`, `connection_id`)
    ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
