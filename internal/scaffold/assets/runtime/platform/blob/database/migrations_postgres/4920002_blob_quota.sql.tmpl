-- +goose Up
CREATE TABLE IF NOT EXISTS pangolin_blob.quotas (
  container text NOT NULL,
  tenant_id text NOT NULL,
  reserved_bytes bigint NOT NULL CHECK (reserved_bytes >= 0),
  PRIMARY KEY (container, tenant_id)
);

INSERT INTO pangolin_blob.quotas (container, tenant_id, reserved_bytes)
SELECT container, tenant_id, COALESCE(SUM(size_bytes), 0)::bigint
FROM pangolin_blob.objects
WHERE state IN ('committed', 'staged')
GROUP BY container, tenant_id
ON CONFLICT (container, tenant_id) DO UPDATE
  SET reserved_bytes = EXCLUDED.reserved_bytes;

ALTER TABLE pangolin_blob.quotas ENABLE ROW LEVEL SECURITY;
ALTER TABLE pangolin_blob.quotas FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS blob_quotas_owner ON pangolin_blob.quotas;
CREATE POLICY blob_quotas_owner ON pangolin_blob.quotas TO pangolin_app
  USING (
    tenant_id = '_host'
    OR (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  )
  WITH CHECK (
    tenant_id = '_host'
    OR (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
  );

DROP POLICY IF EXISTS blob_quotas_worker ON pangolin_blob.quotas;
CREATE POLICY blob_quotas_worker ON pangolin_blob.quotas TO pangolin_worker
  USING (true) WITH CHECK (true);

GRANT SELECT, INSERT, UPDATE, DELETE ON pangolin_blob.quotas TO pangolin_app, pangolin_worker;
-- +goose Down
SELECT 1;
