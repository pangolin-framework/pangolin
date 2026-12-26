-- +goose Up
ALTER TABLE pangolin_filemanagement_entries
  ADD UNIQUE KEY uq_fm_entry_scope_id (tenant_id, scope_kind, scope_id, id);
ALTER TABLE pangolin_filemanagement_entries
  ADD CONSTRAINT fk_fm_scoped_parent
    FOREIGN KEY (tenant_id, scope_kind, scope_id, parent_id)
    REFERENCES pangolin_filemanagement_entries (tenant_id, scope_kind, scope_id, id)
    ON DELETE RESTRICT;
-- +goose Down
SELECT 1;
