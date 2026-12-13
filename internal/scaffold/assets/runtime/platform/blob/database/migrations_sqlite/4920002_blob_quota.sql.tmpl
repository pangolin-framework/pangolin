-- +goose Up
CREATE TABLE IF NOT EXISTS `pangolin_blob_quotas` (
  `container` TEXT NOT NULL,
  `tenant_id` TEXT NOT NULL,
  `reserved_bytes` INTEGER NOT NULL CHECK (`reserved_bytes` >= 0),
  PRIMARY KEY (`container`, `tenant_id`)
);

INSERT INTO `pangolin_blob_quotas` (`container`, `tenant_id`, `reserved_bytes`)
SELECT `container`, `tenant_id`, COALESCE(SUM(`size_bytes`), 0)
FROM `pangolin_blob_objects`
WHERE `state` IN ('committed', 'staged')
GROUP BY `container`, `tenant_id`
ON CONFLICT (`container`, `tenant_id`) DO UPDATE
  SET `reserved_bytes` = excluded.`reserved_bytes`;
-- +goose Down
SELECT 1;
