// Package database persists separately encrypted OIDC records on the current UOW.
package database

import (
	"context"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_*/*.sql
var migrations embed.FS

func MigrationsFor(e database.Engine) fs.FS {
	switch e {
	case database.EnginePostgres, database.EngineMySQL, database.EngineSQLite:
		f, _ := fs.Sub(migrations, "migrations_"+string(e))
		return f
	}
	return nil
}

type Store struct {
	d     database.Dialect
	box   keyring.EnvelopeEncryptor
	table string
}

func New(d database.Dialect, box keyring.EnvelopeEncryptor) (*Store, error) {
	if box == nil || MigrationsFor(d.Engine) == nil {
		return nil, errors.New("oidc: invalid storage configuration")
	}
	return &Store{d.Effective(), box, d.Table("pangolin_oidc", "records")}, nil
}

func current(ctx context.Context) (database.Executor, string, error) {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.Kind != "tenant" || b.Ref.ID != b.Ref.TenantID || b.Ref.ID == "" {
		return nil, "", errors.New("oidc: tenant binding required")
	}
	ex, e := database.Current(ctx)
	return ex, b.Ref.ID, e
}

func aad(tenant, kind, id string, v int64) []byte {
	return []byte(fmt.Sprintf("%q/%q/%q/%d", tenant, kind, id, v))
}

// Lock must precede the first snapshot read. The credential digest row
// serializes contenders even when a database uses repeatable read.
func (s *Store) Lock(ctx context.Context, kind, id string) error {
	ex, t, e := current(ctx)
	if e != nil {
		return e
	}
	p := s.d.Placeholder
	where := " WHERE tenant_id=" + p(1) + " AND category=" + p(2) + " AND record_id=" + p(3)
	clause, e := s.d.RowLockClause(database.RowLockUpdate)
	if e != nil {
		return e
	}
	if clause == "" {
		// SQLite takes the writer reservation on the first write.
		_, e = ex.Exec(ctx, "UPDATE "+s.table+" SET revision=revision"+where, t, kind, id)
		return e
	}
	var v int64
	e = ex.QueryRowWrite(ctx, "SELECT revision FROM "+s.table+where+clause, t, kind, id).Scan(&v)
	if errors.Is(e, database.ErrNoRows) {
		return nil
	}
	return e
}

// Read returns revision zero only for a missing record.
func (s *Store) Read(ctx context.Context, kind, id string) ([]byte, int64, error) {
	ex, t, e := current(ctx)
	if e != nil {
		return nil, 0, e
	}
	p := s.d.Placeholder
	var raw string
	var v int64
	e = ex.QueryRow(ctx, "SELECT payload,revision FROM "+s.table+" WHERE tenant_id="+p(1)+" AND category="+p(2)+" AND record_id="+p(3), t, kind, id).Scan(&raw, &v)
	if errors.Is(e, database.ErrNoRows) {
		return nil, 0, nil
	}
	if e != nil {
		return nil, 0, e
	}
	blob, e := base64.RawStdEncoding.DecodeString(raw)
	if e != nil {
		return nil, 0, e
	}
	data, e := s.box.Decrypt(ctx, "oidc.records."+t, blob, aad(t, kind, id, v))
	return data, v, e
}

// Write uses insert-only semantics at zero, otherwise a conditional update.
func (s *Store) Write(ctx context.Context, kind, id string, v int64, data []byte) error {
	ex, t, e := current(ctx)
	if e != nil {
		return e
	}
	blob, e := s.box.Encrypt(ctx, "oidc.records."+t, data, aad(t, kind, id, v+1))
	if e != nil {
		return e
	}
	raw := base64.RawStdEncoding.EncodeToString(blob)
	if v == 0 {
		_, e = ex.Exec(ctx, "INSERT INTO "+s.table+" (tenant_id,category,record_id,revision,payload) VALUES ("+s.d.Placeholders(1, 5)+")", t, kind, id, 1, raw)
		return e
	}
	p := s.d.Placeholder
	result, e := ex.Exec(ctx, "UPDATE "+s.table+" SET payload="+p(1)+",revision=revision+1 WHERE tenant_id="+p(2)+" AND category="+p(3)+" AND record_id="+p(4)+" AND revision="+p(5), raw, t, kind, id, v)
	if e != nil {
		return e
	}
	if result.RowsAffected != 1 {
		return errors.New("oidc: stale record")
	}
	return nil
}

func (s *Store) IDs(ctx context.Context, kind, after string, limit int) ([]string, error) {
	if limit < 1 || limit > 1001 {
		return nil, errors.New("invalid limit")
	}
	ex, t, e := current(ctx)
	if e != nil {
		return nil, e
	}
	p := s.d.Placeholder
	rows, e := ex.Query(ctx, "SELECT record_id FROM "+s.table+" WHERE tenant_id="+p(1)+" AND category="+p(2)+" AND record_id>"+p(3)+" ORDER BY record_id LIMIT "+p(4), t, kind, after, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Delete fences cleanup against a concurrent state change.
func (s *Store) Delete(ctx context.Context, kind, id string, revision int64) (bool, error) {
	ex, t, e := current(ctx)
	if e != nil {
		return false, e
	}
	p := s.d.Placeholder
	result, e := ex.Exec(ctx, "DELETE FROM "+s.table+" WHERE tenant_id="+p(1)+" AND category="+p(2)+" AND record_id="+p(3)+" AND revision="+p(4), t, kind, id, revision)
	if e != nil {
		return false, e
	}
	return result.RowsAffected == 1, nil
}
