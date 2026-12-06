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
	"github.com/pangolin-framework/pangolin/persistence/uow"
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
// and SQLite. When called inside an active UOW, operations automatically
// participate in the UOW transaction via database.Current(ctx), falling back to
// DB only when no UOW is active (uow.ErrRequired).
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

type sqlRunner interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (dbport.Rows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowRunner struct{ e dbport.Executor }

func (r uowRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.e.Exec(ctx, q, args...)
	return res.RowsAffected, err
}
func (r uowRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	return r.e.Query(ctx, q, args...)
}
func (r uowRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.e.QueryRow(ctx, q, args...)
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type dbRunner struct{ db *sql.DB }

func (r dbRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (r dbRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}
func (r dbRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.db.QueryRowContext(ctx, q, args...)
}

func (s *Store) runner(ctx context.Context) (sqlRunner, error) {
	ex, err := dbport.Current(ctx)
	if err == nil && ex != nil {
		return uowRunner{e: ex}, nil
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return dbRunner{db: s.DB}, nil
}

func (s *Store) InsertStaged(ctx context.Context, obj blob.Object) error {
	if ctx == nil || obj.ID == "" || obj.Container == "" {
		return blob.ErrInvalid
	}
	r, err := s.runner(ctx)
	if err != nil {
		return err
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
	_, err = r.exec(ctx, q,
		obj.ID, obj.Container, obj.TenantID, obj.ScopeKind, obj.ScopeID,
		obj.LogicalName, obj.StorageKey, obj.ContentType, obj.SizeBytes, obj.SHA256,
		string(obj.State), expParam, dbport.TimestampParam(d, obj.CreatedAt.UTC()),
	)
	return err
}

func (s *Store) Commit(ctx context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (blob.Object, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return blob.Object{}, err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, committedAt.UTC())
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, expires_at = NULL, committed_at = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = %s AND (expires_at IS NULL OR expires_at > %s)",
		s.table(),
		d.Placeholder(1), d.Placeholder(2),
		d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
		d.Placeholder(8), d.Placeholder(9),
	)
	aff, err := r.exec(ctx, q, string(blob.StateCommitted), ts, id, container, tenantID, scopeKind, scopeID, string(blob.StateStaged), ts)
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
	r, err := s.runner(ctx)
	if err != nil {
		return blob.Object{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, expires_at, created_at, committed_at FROM %s "+
			"WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	row := r.queryRow(ctx, q, id, container, tenantID, scopeKind, scopeID)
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
	r, err := s.runner(ctx)
	if err != nil {
		return blob.Object{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	_, err = r.exec(ctx, q, string(blob.StateDeleting), id, container, tenantID, scopeKind, scopeID)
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
	return obj, nil
}

// MarkDeletingIfCommitted atomically transitions a blob from StateCommitted to
// StateDeleting, returning ErrStateConflict if the row is no longer committed.
func (s *Store) MarkDeletingIfCommitted(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (blob.Object, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return blob.Object{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	aff, err := r.exec(ctx, q, string(blob.StateDeleting), id, container, tenantID, scopeKind, scopeID, string(blob.StateCommitted))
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

// ClaimExpiredStaged atomically transitions an expired staged row to
// StateDeleting before orphan GC deletes physical bytes.
func (s *Store) ClaimExpiredStaged(ctx context.Context, id string, now time.Time) (bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s WHERE id = %s AND state = %s AND expires_at IS NOT NULL AND expires_at <= %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	aff, err := r.exec(ctx, q, string(blob.StateDeleting), id, string(blob.StateStaged), dbport.TimestampParam(d, now.UTC()))
	if err != nil {
		return false, err
	}
	return aff > 0, nil
}

func (s *Store) DeleteRecord(ctx context.Context, id string) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE id = %s AND state = %s", s.table(), d.Placeholder(1), d.Placeholder(2))
	_, err = r.exec(ctx, q, id, string(blob.StateDeleting))
	return err
}

func (s *Store) ListOrphans(ctx context.Context, now time.Time, limit int) ([]blob.Object, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, expires_at, created_at, committed_at FROM %s "+
			"WHERE state = %s OR (state = %s AND expires_at IS NOT NULL AND expires_at <= %s) ORDER BY created_at ASC LIMIT %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := r.query(ctx, q, string(blob.StateDeleting), string(blob.StateStaged), dbport.TimestampParam(d, now.UTC()), limit)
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
	r, err := s.runner(ctx)
	if err != nil {
		return blob.UsageSummary{}, err
	}
	d := s.Dialect.Effective()
	var rows dbport.Rows
	if d.Engine == dbport.EnginePostgres {
		q := fmt.Sprintf(
			"SELECT state, total_bytes, object_count FROM pangolin_blob.tenant_usage(%s, %s)",
			d.Placeholder(1), d.Placeholder(2),
		)
		rows, err = r.query(ctx, q, container, tenantID)
	} else {
		q := fmt.Sprintf(
			"SELECT state, COALESCE(SUM(size_bytes), 0), COUNT(*) FROM %s WHERE container = %s AND tenant_id = %s AND state IN (%s, %s) GROUP BY state",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		rows, err = r.query(ctx, q, container, tenantID, string(blob.StateCommitted), string(blob.StateStaged))
	}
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
		t, err := dbport.ParseTimestamp(rawExp)
		if err != nil {
			return blob.Object{}, err
		}
		obj.ExpiresAt = &t
	}
	created, err := dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return blob.Object{}, err
	}
	obj.CreatedAt = created
	if rawCommitted != nil {
		t, err := dbport.ParseTimestamp(rawCommitted)
		if err != nil {
			return blob.Object{}, err
		}
		obj.CommittedAt = &t
	}
	return obj, nil
}

var (
	_ blob.MetadataStore            = (*Store)(nil)
	_ blob.CommittedTransitionStore = (*Store)(nil)
	_ blob.ExpiredStagedClaimStore  = (*Store)(nil)
)
