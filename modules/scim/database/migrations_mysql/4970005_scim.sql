-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_scim_users` (
  `tenant_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `account_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  `user_name` VARCHAR(255) NOT NULL,
  `user_name_norm` VARCHAR(255) NOT NULL,
  `external_id` VARCHAR(255) NOT NULL DEFAULT '',
  `external_id_norm` VARCHAR(255) NOT NULL DEFAULT '',
  `active` TINYINT(1) NOT NULL DEFAULT 1,
  `display_name` VARCHAR(255) NOT NULL DEFAULT '',
  `display_name_norm` VARCHAR(255) NOT NULL DEFAULT '',
  `primary_email` VARCHAR(255) NOT NULL DEFAULT '',
  `primary_email_norm` VARCHAR(255) NOT NULL DEFAULT '',
  `resource_json` TEXT NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_scim_users_username` (`tenant_id`, `user_name_norm`),
  KEY `idx_scim_users_external` (`tenant_id`, `external_id_norm`),
  KEY `idx_scim_users_email` (`tenant_id`, `primary_email_norm`),
  KEY `idx_scim_users_display` (`tenant_id`, `display_name_norm`),
  KEY `idx_scim_users_active` (`tenant_id`, `active`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `pangolin_scim_groups` (
  `tenant_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `display_name` VARCHAR(255) NOT NULL,
  `display_name_norm` VARCHAR(255) NOT NULL,
  `external_id` VARCHAR(255) NOT NULL DEFAULT '',
  `external_id_norm` VARCHAR(255) NOT NULL DEFAULT '',
  `role_ids_json` TEXT NOT NULL,
  `resource_json` TEXT NOT NULL,
  `version` BIGINT NOT NULL DEFAULT 1,
  `created_at` DATETIME(6) NOT NULL,
  `updated_at` DATETIME(6) NOT NULL,
  PRIMARY KEY (`tenant_id`, `id`),
  UNIQUE KEY `uq_scim_groups_name` (`tenant_id`, `display_name_norm`),
  KEY `idx_scim_groups_external` (`tenant_id`, `external_id_norm`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE IF NOT EXISTS `pangolin_scim_group_members` (
  `tenant_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `group_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `user_id` VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `display` VARCHAR(255) NOT NULL DEFAULT '',
  `member_type` VARCHAR(32) NOT NULL DEFAULT '',
  PRIMARY KEY (`tenant_id`, `group_id`, `user_id`),
  KEY `idx_scim_group_members_user` (`tenant_id`, `user_id`),
  CONSTRAINT `fk_scim_gm_group` FOREIGN KEY (`tenant_id`, `group_id`)
    REFERENCES `pangolin_scim_groups` (`tenant_id`, `id`) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
-- +goose Down
SELECT 1;
