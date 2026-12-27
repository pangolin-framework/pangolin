-- +goose Up
-- Only detach invalid cross-scope links. Keep the original owner, ID,
-- subtree, storage data and quota. Avoid clobbering a same-named root.
CREATE TEMP TABLE pg_fm_recovered AS
SELECT c.id, CASE WHEN EXISTS (
  SELECT 1 FROM pangolin_filemanagement_entries sibling
  WHERE sibling.tenant_id = c.tenant_id AND sibling.scope_kind = c.scope_kind
    AND sibling.scope_id = c.scope_id AND sibling.normalized_name = c.normalized_name
    AND sibling.id <> c.id AND sibling.deleted_at IS NULL
    AND (sibling.parent_id IS NULL OR EXISTS (
      SELECT 1 FROM pangolin_filemanagement_entries sp
      WHERE sp.id = sibling.parent_id AND (sp.tenant_id <> sibling.tenant_id
        OR sp.scope_kind <> sibling.scope_kind OR sp.scope_id <> sibling.scope_id)
    ))
) THEN 'recovered-' || lower(hex(randomblob(16))) END AS replacement
FROM pangolin_filemanagement_entries c JOIN pangolin_filemanagement_entries p ON p.id = c.parent_id
WHERE p.tenant_id <> c.tenant_id OR p.scope_kind <> c.scope_kind OR p.scope_id <> c.scope_id;

-- uq_fm_active_root_name below enforces DB-level uniqueness for active ready
-- root entries (including recovered rows whose legacy key is ID-specific).
UPDATE pangolin_filemanagement_entries AS e
SET parent_id = NULL, name = COALESCE(r.replacement, e.name),
    normalized_name = COALESCE(r.replacement, e.normalized_name),
    active_name_key = CASE WHEN e.active_name_key IS NOT NULL THEN 'recovered:' || e.id END,
    version = e.version + 1
FROM pg_fm_recovered r WHERE r.id = e.id;
DROP TABLE pg_fm_recovered;
CREATE UNIQUE INDEX IF NOT EXISTS uq_fm_active_root_name
  ON pangolin_filemanagement_entries (tenant_id, scope_kind, scope_id, normalized_name)
  WHERE parent_id IS NULL AND deleted_at IS NULL AND state = 'ready';
-- +goose Down
SELECT 1;
