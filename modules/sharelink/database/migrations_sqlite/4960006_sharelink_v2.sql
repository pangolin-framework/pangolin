-- +goose Up
ALTER TABLE pangolin_sharelink_links
  ADD COLUMN short_code_hash TEXT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_sharelink_short_code_hash
  ON pangolin_sharelink_links (short_code_hash)
  WHERE short_code_hash IS NOT NULL AND short_code_hash <> '';

-- +goose Down
SELECT 1;
