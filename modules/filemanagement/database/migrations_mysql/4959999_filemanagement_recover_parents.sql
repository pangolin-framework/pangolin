-- pangolin:preflight-for 4960008
-- +goose Up
DROP PROCEDURE IF EXISTS pangolin_recover_file_parents;
-- +goose StatementBegin
CREATE PROCEDURE pangolin_recover_file_parents()
BEGIN
IF EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'pangolin_filemanagement_entries') THEN
-- Only detach invalid cross-scope links. Keep the original owner, ID,
-- subtree, storage data and quota. Avoid clobbering a same-named root.
CREATE TEMPORARY TABLE pg_fm_recovered AS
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
) THEN CONCAT('recovered-', LOWER(HEX(RANDOM_BYTES(16)))) END AS replacement
FROM pangolin_filemanagement_entries c JOIN pangolin_filemanagement_entries p ON p.id = c.parent_id
WHERE p.tenant_id <> c.tenant_id OR p.scope_kind <> c.scope_kind OR p.scope_id <> c.scope_id;

-- Use an ID-specific legacy key. The scoped normalized-name lookup also
-- covers these entries until the next move writes their canonical digest.
UPDATE pangolin_filemanagement_entries AS e JOIN pg_fm_recovered r ON r.id = e.id
SET parent_id = NULL, name = COALESCE(r.replacement, e.name),
    normalized_name = COALESCE(r.replacement, e.normalized_name),
    active_name_key = CASE WHEN e.active_name_key IS NOT NULL THEN CONCAT('recovered:', e.id) END,
    version = e.version + 1;
DROP TEMPORARY TABLE pg_fm_recovered;
END IF;
END;
-- +goose StatementEnd
CALL pangolin_recover_file_parents();
DROP PROCEDURE pangolin_recover_file_parents;
-- +goose Down
SELECT 1;
