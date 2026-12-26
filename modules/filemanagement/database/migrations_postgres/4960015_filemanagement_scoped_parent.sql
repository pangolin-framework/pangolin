-- +goose Up
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'uq_fm_entry_scope_id') THEN
    ALTER TABLE pangolin_filemanagement.entries
      ADD CONSTRAINT uq_fm_entry_scope_id UNIQUE (tenant_id, scope_kind, scope_id, id);
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_fm_scoped_parent') THEN
    ALTER TABLE pangolin_filemanagement.entries
      ADD CONSTRAINT fk_fm_scoped_parent
      FOREIGN KEY (tenant_id, scope_kind, scope_id, parent_id)
      REFERENCES pangolin_filemanagement.entries (tenant_id, scope_kind, scope_id, id)
      ON DELETE RESTRICT;
  END IF;
END $$;
-- +goose StatementEnd
-- +goose Down
SELECT 1;
