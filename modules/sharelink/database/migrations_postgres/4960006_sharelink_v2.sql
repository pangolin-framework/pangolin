-- +goose Up
ALTER TABLE pangolin_sharelink.links
  ADD COLUMN IF NOT EXISTS short_code_hash text NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_sharelink_short_code_hash
  ON pangolin_sharelink.links (short_code_hash)
  WHERE short_code_hash IS NOT NULL AND short_code_hash <> '';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pangolin_sharelink.get_by_short_code_hash(p_short_hash text)
RETURNS SETOF pangolin_sharelink.links
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pangolin_sharelink
AS $$
  SELECT *
  FROM pangolin_sharelink.links
  WHERE p_short_hash IS NOT NULL
    AND p_short_hash <> ''
    AND short_code_hash = p_short_hash
  LIMIT 1;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION pangolin_sharelink.get_by_short_code_hash(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION pangolin_sharelink.get_by_short_code_hash(text) TO pangolin_app, pangolin_worker;

-- +goose Down
SELECT 1;
