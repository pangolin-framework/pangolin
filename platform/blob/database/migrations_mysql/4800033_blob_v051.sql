-- +goose Up
ALTER TABLE `pangolin_blob_objects`
  CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin,
  DROP INDEX `uq_blob_storage_key`,
  ADD UNIQUE KEY `uq_blob_storage_key` (`storage_key`);
-- +goose Down
SELECT 1;
