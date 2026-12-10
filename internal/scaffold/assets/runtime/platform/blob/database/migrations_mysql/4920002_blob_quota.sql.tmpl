-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_blob_quotas` (
  `container` VARCHAR(128) NOT NULL,
  `tenant_id` VARCHAR(128) NOT NULL,
  `reserved_bytes` BIGINT NOT NULL,
  PRIMARY KEY (`container`, `tenant_id`),
  CONSTRAINT `chk_blob_quota_reserved` CHECK (`reserved_bytes` >= 0)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

INSERT INTO `pangolin_blob_quotas` (`container`, `tenant_id`, `reserved_bytes`)
SELECT `container`, `tenant_id`, COALESCE(SUM(`size_bytes`), 0)
FROM `pangolin_blob_objects`
WHERE `state` IN ('committed', 'staged')
GROUP BY `container`, `tenant_id`
ON DUPLICATE KEY UPDATE `reserved_bytes` = VALUES(`reserved_bytes`);
-- +goose Down
SELECT 1;
