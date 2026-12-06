-- +goose Up
DROP POLICY IF EXISTS sequence_owner ON pangolin_sequence.sequences;
CREATE POLICY sequence_owner ON pangolin_sequence.sequences TO pangolin_app
  USING (
    (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
    OR (tenant_id = '' AND COALESCE(current_setting('app.scope_kind', true), '') = 'host')
  )
  WITH CHECK (
    (tenant_id <> '' AND tenant_id = COALESCE(current_setting('app.tenant_id', true), ''))
    OR (tenant_id = '' AND COALESCE(current_setting('app.scope_kind', true), '') = 'host')
  );
-- +goose Down
SELECT 1;
