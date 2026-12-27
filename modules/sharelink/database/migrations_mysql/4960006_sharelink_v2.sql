-- +goose Up
ALTER TABLE pangolin_sharelink_links
  ADD COLUMN short_code_hash VARCHAR(128) COLLATE utf8mb4_bin NULL;

CREATE UNIQUE INDEX uq_sharelink_short_code_hash
  ON pangolin_sharelink_links (short_code_hash);

-- +goose Down
SELECT 1;
