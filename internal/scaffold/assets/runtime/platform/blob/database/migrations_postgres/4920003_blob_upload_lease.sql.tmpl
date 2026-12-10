-- +goose Up
ALTER TABLE pangolin_blob.objects
  DROP CONSTRAINT IF EXISTS objects_state_check;

ALTER TABLE pangolin_blob.objects
  ADD CONSTRAINT objects_state_check CHECK (state IN ('uploading', 'staged', 'committed', 'deleting'));

ALTER TABLE pangolin_blob.objects
  ADD COLUMN IF NOT EXISTS upload_token text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS upload_lease_until timestamptz;

CREATE INDEX IF NOT EXISTS idx_blob_objects_upload_lease
  ON pangolin_blob.objects (state, upload_lease_until);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pangolin_blob.tenant_usage(p_container text, p_tenant_id text)
RETURNS TABLE (state text, total_bytes bigint, object_count bigint)
LANGUAGE plpgsql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pangolin_blob
AS $$
DECLARE
  v_tenant text := COALESCE(current_setting('app.tenant_id', true), '');
BEGIN
  IF p_tenant_id <> '_host' THEN
    IF v_tenant <> '' THEN
      IF v_tenant <> p_tenant_id THEN
        RETURN;
      END IF;
    ELSIF session_user = 'pangolin_app' THEN
      RETURN;
    END IF;
  END IF;
  RETURN QUERY
    SELECT o.state, COALESCE(SUM(o.size_bytes), 0)::bigint, COUNT(*)::bigint
    FROM pangolin_blob.objects o
    WHERE o.container = p_container
      AND o.tenant_id = p_tenant_id
      AND o.state IN ('committed', 'staged', 'uploading')
    GROUP BY o.state;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION pangolin_blob.tenant_usage(text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION pangolin_blob.tenant_usage(text, text) TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
