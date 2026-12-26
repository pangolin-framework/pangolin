-- +goose Up
CREATE UNIQUE INDEX IF NOT EXISTS uq_fm_entry_scope_id
  ON pangolin_filemanagement_entries (tenant_id, scope_kind, scope_id, id);
DROP TRIGGER IF EXISTS trg_fm_scoped_parent_ins;
-- +goose StatementBegin
CREATE TRIGGER trg_fm_scoped_parent_ins
BEFORE INSERT ON pangolin_filemanagement_entries
FOR EACH ROW
WHEN NEW.parent_id IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'FOREIGN_PARENT_SCOPE_VIOLATION')
  WHERE NOT EXISTS (
    SELECT 1 FROM pangolin_filemanagement_entries p
    WHERE p.id = NEW.parent_id
      AND p.tenant_id = NEW.tenant_id
      AND p.scope_kind = NEW.scope_kind
      AND p.scope_id = NEW.scope_id
      AND p.kind = 'directory'
  );
END;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS trg_fm_scoped_parent_upd;
-- +goose StatementBegin
CREATE TRIGGER trg_fm_scoped_parent_upd
BEFORE UPDATE OF parent_id, tenant_id, scope_kind, scope_id ON pangolin_filemanagement_entries
FOR EACH ROW
WHEN NEW.parent_id IS NOT NULL
BEGIN
  SELECT RAISE(ABORT, 'FOREIGN_PARENT_SCOPE_VIOLATION')
  WHERE NOT EXISTS (
    SELECT 1 FROM pangolin_filemanagement_entries p
    WHERE p.id = NEW.parent_id
      AND p.tenant_id = NEW.tenant_id
      AND p.scope_kind = NEW.scope_kind
      AND p.scope_id = NEW.scope_id
      AND p.kind = 'directory'
  );
END;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
