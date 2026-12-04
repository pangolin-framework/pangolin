// Package database implements a cross-database persistent blob.MetadataStore
// across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migration 4700003_blob.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/blob"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the blob SQL migrations for engine.
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// Store persists blob metadata and usage statistics across PostgreSQL, MySQL 8.4,
// and SQLite. When called inside an active UOW, Commit and MarkDeleting
// automatically participate in the UOW transaction via database.Current(ctx).
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", blob.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string { return s.Dialect.Effective().Table("pangolin_blob", "objects") }

func (s *Store) exec(ctx context.Context, query string, args ...any) (int64, error) {
	if ex, err := dbport.Current(ctx); err == nil {
		res, err := ex.Exec(ctx, query, args...)
		return res.RowsAffected, err
	}
	res, err := s.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	if ex, err := dbport.Current(ctx); err == nil {
		return ex.QueryRow(ctx, query, args...)
	}
	return s.DB.QueryRowContext(ctx, query, args...)
}

func (s *Store) InsertStaged(ctx context.Context, obj blob.Object) error {
	if ctx == nil || obj.ID == "" || obj.Container == "" {
		return blob.ErrInvalid
	}
	d := s.Dialect.Effective()
	var expParam any
	if obj.ExpiresAt != nil {
		expParam = dbport.TimestampParam(d, obj.ExpiresAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, expires_at, created_at) VALUES (%s)",
		s.table(), d.Placeholders(1, 13),
	)
	_, err := s.exec(ctx, q,
		obj.ID, obj.Container, obj.TenantID, obj.ScopeKind, obj.ScopeID,
		obj.LogicalName, obj.StorageKey, obj.ContentType, obj.SizeBytes, obj.SHA256,
		string(obj.State), expParam, dbport.TimestampParam(d, obj.CreatedAt.UTC()),
	)
	return err
}

func (s *Store) Commit(ctx context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (blob.Object, error) {
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, committedAt.UTC())
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, expires_at = NULL, committed_at = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = %s",
		s.table(),
		d.Placeholder(1), d.Placeholder(2),
		d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
		d.Placeholder(8),
	)
	aff, err := s.exec(ctx, q, string(blob.StateCommitted), ts, id, container, tenantID, scopeKind, scopeID, string(blob.StateStaged))
	if err != nil {
		return blob.Object{}, err
	}
	obj, found, err := s.Get(ctx, id, container, tenantID, scopeKind, scopeID)
	if err != nil {
		return blob.Object{}, err
	}
	if !found {
		return blob.Object{}, blob.ErrNotFound
	}
	if aff == 0 {
		return blob.Object{}, blob.ErrStateConflict
	}
	return obj, nil
}

func (s *Store) Get(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (blob.Object, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, expires_at, created_at, committed_at FROM %s "+
			"WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	row := s.queryRow(ctx, q, id, container, tenantID, scopeKind, scopeID)
	obj, err := scanObject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return blob.Object{}, false, nil
	}
	if err != nil {
		return blob.Object{}, false, err
	}
	return obj, true, nil
}

func (s *Store) MarkDeleting(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (blob.Object, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	aff, err := s.exec(ctx, q, string(blob.StateDeleting), id, container, tenantID, scopeKind, scopeID)
	if err != nil {
		return blob.Object{}, err
	}
	if aff == 0 {
		return blob.Object{}, blob.ErrNotFound
	}
	obj, found, err := s.Get(ctx, id, container, tenantID, scopeKind, scopeID)
	if err != nil || !found {
		return blob.Object{}, blob.ErrNotFound
	}
	return obj, nil
}

func (s *Store) DeleteRecord(ctx context.Context, id string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE id = %s", s.table(), d.Placeholder(1))
	_, err := s.DB.ExecContext(ctx, q, id)
	return err
}

func (s *Store) ListOrphans(ctx context.Context, now time.Time, limit int) ([]blob.Object, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, expires_at, created_at, committed_at FROM %s "+
			"WHERE state = %s OR (state = %s AND expires_at IS NOT NULL AND expires_at <= %s) ORDER BY created_at ASC LIMIT %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := s.DB.QueryContext(ctx, q, string(blob.StateDeleting), string(blob.StateStaged), dbport.TimestampParam(d, now.UTC()), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []blob.Object
	for rows.Next() {
		obj, err := scanObject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, obj)
	}
	return out, rows.Err()
}

func (s *Store) Usage(ctx context.Context, container, tenantID string) (blob.UsageSummary, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT state, COALESCE(SUM(size_bytes), 0), COUNT(*) FROM %s WHERE container = %s AND tenant_id = %s AND state IN (%s, %s) GROUP BY state",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := s.DB.QueryContext(ctx, q, container, tenantID, string(blob.StateCommitted), string(blob.StateStaged))
	if err != nil {
		return blob.UsageSummary{}, err
	}
	defer rows.Close()
	var u blob.UsageSummary
	for rows.Next() {
		var state string
		var totalBytes, cnt int64
		if err := rows.Scan(&state, &totalBytes, &cnt); err != nil {
			return blob.UsageSummary{}, err
		}
		switch blob.State(state) {
		case blob.StateCommitted:
			u.CommittedBytes = totalBytes
			u.ObjectCount = cnt
		case blob.StateStaged:
			u.StagedBytes = totalBytes
		}
	}
	return u, rows.Err()
}

func scanObject(r dbport.Row) (blob.Object, error) {
	var obj blob.Object
	var state string
	var rawExp, rawCreated, rawCommitted any
	if err := r.Scan(
		&obj.ID, &obj.Container, &obj.TenantID, &obj.ScopeKind, &obj.ScopeID,
		&obj.LogicalName, &obj.StorageKey, &obj.ContentType, &obj.SizeBytes, &obj.SHA256,
		&state, &rawExp, &rawCreated, &rawCommitted,
	); err != nil {
		return blob.Object{}, err
	}
	obj.State = blob.State(state)
	if rawExp != nil {
		if t, err := dbport.ParseTimestamp(rawExp); err == nil {
			obj.ExpiresAt = &t
		}
	}
	if t, err := dbport.ParseTimestamp(rawCreated); err == nil {
		obj.CreatedAt = t
	}
	if rawCommitted != nil {
		if t, err := dbport.ParseTimestamp(rawCommitted); err == nil {
			obj.CommittedAt = &t
		}
	}
	return obj, nil
}

var _ blob.MetadataStore = (*Store)(nil)
