-- +goose Up
ALTER TABLE pangolin_objectversioning.versions
  DROP CONSTRAINT IF EXISTS versions_tenant_id_object_type_object_id_number_key,
  DROP CONSTRAINT IF EXISTS uq_objver_versions_num;

ALTER TABLE pangolin_objectversioning.versions
  ADD CONSTRAINT uq_objver_versions_num UNIQUE (tenant_id, scope_kind, scope_id, object_type, object_id, number);

DROP INDEX IF EXISTS pangolin_objectversioning.idx_objver_versions_asof;
CREATE INDEX IF NOT EXISTS idx_objver_versions_asof
  ON pangolin_objectversioning.versions (tenant_id, scope_kind, scope_id, object_type, object_id, effective_from DESC);

ALTER TABLE pangolin_objectversioning.labels
  DROP CONSTRAINT IF EXISTS labels_pkey;
ALTER TABLE pangolin_objectversioning.labels
  ADD CONSTRAINT labels_pkey PRIMARY KEY (tenant_id, scope_kind, scope_id, object_type, object_id, label);

ALTER TABLE pangolin_objectversioning.pins
  DROP CONSTRAINT IF EXISTS pins_pkey;
ALTER TABLE pangolin_objectversioning.pins
  ADD CONSTRAINT pins_pkey PRIMARY KEY (tenant_id, scope_kind, scope_id, version_id, holder);

DROP POLICY IF EXISTS objver_versions_owner ON pangolin_objectversioning.versions;
CREATE POLICY objver_versions_owner ON pangolin_objectversioning.versions TO pangolin_app
  USING (
    tenant_id = COALESCE(current_setting('app.tenant_id', true), '')
    AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '')
    AND scope_id = COALESCE(current_setting('app.scope_id', true), '')
  )
  WITH CHECK (
    tenant_id = COALESCE(current_setting('app.tenant_id', true), '')
    AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '')
    AND scope_id = COALESCE(current_setting('app.scope_id', true), '')
  );

DROP POLICY IF EXISTS objver_labels_owner ON pangolin_objectversioning.labels;
CREATE POLICY objver_labels_owner ON pangolin_objectversioning.labels TO pangolin_app
  USING (
    tenant_id = COALESCE(current_setting('app.tenant_id', true), '')
    AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '')
    AND scope_id = COALESCE(current_setting('app.scope_id', true), '')
  )
  WITH CHECK (
    tenant_id = COALESCE(current_setting('app.tenant_id', true), '')
    AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '')
    AND scope_id = COALESCE(current_setting('app.scope_id', true), '')
  );

DROP POLICY IF EXISTS objver_pins_owner ON pangolin_objectversioning.pins;
CREATE POLICY objver_pins_owner ON pangolin_objectversioning.pins TO pangolin_app
  USING (
    tenant_id = COALESCE(current_setting('app.tenant_id', true), '')
    AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '')
    AND scope_id = COALESCE(current_setting('app.scope_id', true), '')
  )
  WITH CHECK (
    tenant_id = COALESCE(current_setting('app.tenant_id', true), '')
    AND scope_kind = COALESCE(current_setting('app.scope_kind', true), '')
    AND scope_id = COALESCE(current_setting('app.scope_id', true), '')
  );
-- +goose Down
SELECT 1;
