-- +goose Up
ALTER TABLE `pangolin_blob_objects`
  DROP CHECK `chk_blob_state`,
  ADD COLUMN `upload_token` VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN `upload_lease_until` DATETIME(6) NULL,
  ADD CONSTRAINT `chk_blob_state` CHECK (`state` IN ('uploading', 'staged', 'committed', 'deleting')),
  ADD KEY `idx_blob_objects_upload_lease` (`state`, `upload_lease_until`);
-- +goose Down
SELECT 1;
