-- pangolin:preflight-for 4960008
-- +goose Up
-- +goose StatementBegin
DO $$ BEGIN
IF to_regclass('pangolin_filemanagement.entries') IS NOT NULL THEN
-- Only detach invalid cross-scope links. Keep the original owner, ID,
-- subtree, storage data and quota. Avoid clobbering a same-named root.
CREATE TEMP TABLE pg_fm_recovered AS
SELECT c.id, CASE WHEN EXISTS (
  SELECT 1 FROM pangolin_filemanagement.entries sibling
  WHERE sibling.tenant_id = c.tenant_id AND sibling.scope_kind = c.scope_kind
    AND sibling.scope_id = c.scope_id AND sibling.normalized_name = c.normalized_name
    AND sibling.id <> c.id AND sibling.deleted_at IS NULL
    AND (sibling.parent_id IS NULL OR EXISTS (
      SELECT 1 FROM pangolin_filemanagement.entries sp
      WHERE sp.id = sibling.parent_id AND (sp.tenant_id <> sibling.tenant_id
        OR sp.scope_kind <> sibling.scope_kind OR sp.scope_id <> sibling.scope_id)
    ))
) THEN 'recovered-' || gen_random_uuid()::text END AS replacement
FROM pangolin_filemanagement.entries c JOIN pangolin_filemanagement.entries p ON p.id = c.parent_id
WHERE p.tenant_id <> c.tenant_id OR p.scope_kind <> c.scope_kind OR p.scope_id <> c.scope_id;

-- Compute the canonical root ActiveNameKey (length-prefixed SHA-256 of "",
-- normalized_name) so uq_fm_active_name immediately enforces uniqueness.
UPDATE pangolin_filemanagement.entries AS e
SET parent_id = NULL,
    name = COALESCE(r.replacement, e.name),
    normalized_name = COALESCE(r.replacement, e.normalized_name),
    active_name_key = CASE WHEN e.active_name_key IS NOT NULL THEN
      encode(
        sha256(
          int8send(0::bigint)
          || int8send(octet_length(COALESCE(r.replacement, e.normalized_name))::bigint)
          || convert_to(COALESCE(r.replacement, e.normalized_name), 'UTF8')
        ),
        'hex'
      )
    END,
    version = e.version + 1
FROM pg_fm_recovered r WHERE r.id = e.id;
DROP TABLE pg_fm_recovered;
END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
