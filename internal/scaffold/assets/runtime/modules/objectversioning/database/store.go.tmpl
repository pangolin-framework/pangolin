// Package database implements dialect-neutral persistence for
// modules/objectversioning across PostgreSQL (with FORCE RLS), MySQL 8.4, and
// SQLite (migration 4800004_objectversioning.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the objectversioning SQL migrations for engine.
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

// Store implements objectversioning.Store across PostgreSQL, MySQL, and SQLite.
// Participates in the active UOW Executor when present on ctx.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral objectversioning Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, objectversioning.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) versionsTable() string {
	return s.Dialect.Effective().Table("pangolin_objectversioning", "versions")
}
func (s *Store) labelsTable() string {
	return s.Dialect.Effective().Table("pangolin_objectversioning", "labels")
}
func (s *Store) pinsTable() string {
	return s.Dialect.Effective().Table("pangolin_objectversioning", "pins")
}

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
	aff, _ := res.RowsAffected()
	return aff, nil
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

func (s *Store) runner(ctx context.Context) sqlRunner {
	if exec, err := dbport.Current(ctx); err == nil && exec != nil {
		return uowRunner{e: exec}
	}
	return dbRunner{db: s.DB}
}

func scanVersion(r dbport.Row) (objectversioning.Version, error) {
	var v objectversioning.Version
	var rawEff, rawCreated any
	if err := r.Scan(
		&v.ID, &v.TenantID, &v.ScopeKind, &v.ScopeID,
		&v.ObjectType, &v.ObjectID, &v.Number, &v.Content, &v.ContentHash,
		&rawEff, &v.RestoredFromVersionID, &v.ActorID, &v.Note, &rawCreated,
	); err != nil {
		return objectversioning.Version{}, err
	}
	if rawEff != nil {
		if ts, err := dbport.ParseTimestamp(rawEff); err == nil {
			v.EffectiveFrom = &ts
		}
	}
	if ts, err := dbport.ParseTimestamp(rawCreated); err == nil {
		v.CreatedAt = ts
	}
	return v, nil
}

const versionCols = "id, tenant_id, scope_kind, scope_id, object_type, object_id, number, content, content_hash, effective_from, restored_from_version_id, actor_id, note, created_at"

func (s *Store) InsertVersion(ctx context.Context, v objectversioning.Version) error {
	d := s.Dialect.Effective()
	var effParam any
	if v.EffectiveFrom != nil {
		effParam = dbport.TimestampParam(d, v.EffectiveFrom.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		s.versionsTable(), versionCols, d.Placeholders(1, 14),
	)
	_, err := s.runner(ctx).exec(ctx, q,
		v.ID, v.TenantID, v.ScopeKind, v.ScopeID,
		v.ObjectType, v.ObjectID, v.Number, v.Content, v.ContentHash,
		effParam, v.RestoredFromVersionID, v.ActorID, v.Note,
		dbport.TimestampParam(d, v.CreatedAt.UTC()),
	)
	if dbport.IsUniqueViolation(err) {
		return objectversioning.ErrVersionConflict
	}
	return err
}

func (s *Store) GetLatestVersion(ctx context.Context, tenantID, objectType, objectID string) (objectversioning.Version, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND object_type = %s AND object_id = %s ORDER BY number DESC LIMIT 1",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	v, err := scanVersion(s.runner(ctx).queryRow(ctx, q, tenantID, objectType, objectID))
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Version{}, false, nil
	}
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	return v, true, nil
}

func (s *Store) GetVersionByID(ctx context.Context, tenantID, versionID string) (objectversioning.Version, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND id = %s",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	v, err := scanVersion(s.runner(ctx).queryRow(ctx, q, tenantID, versionID))
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Version{}, false, nil
	}
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	return v, true, nil
}

func (s *Store) ListVersions(ctx context.Context, tenantID, objectType, objectID string) ([]objectversioning.Version, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND object_type = %s AND object_id = %s ORDER BY number DESC",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := s.runner(ctx).query(ctx, q, tenantID, objectType, objectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]objectversioning.Version, 0)
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) GetAsOf(ctx context.Context, tenantID, objectType, objectID string, at time.Time) (objectversioning.Version, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND object_type = %s AND object_id = %s AND effective_from IS NOT NULL AND effective_from <= %s "+
			"ORDER BY effective_from DESC, number DESC LIMIT 1",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	v, err := scanVersion(s.runner(ctx).queryRow(ctx, q, tenantID, objectType, objectID, dbport.TimestampParam(d, at.UTC())))
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Version{}, false, nil
	}
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	return v, true, nil
}

func (s *Store) DeleteVersion(ctx context.Context, tenantID, versionID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND id = %s",
		s.versionsTable(), d.Placeholder(1), d.Placeholder(2))
	_, err := s.runner(ctx).exec(ctx, q, tenantID, versionID)
	return err
}

func (s *Store) UpsertLabel(ctx context.Context, l objectversioning.Label) error {
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, l.UpdatedAt.UTC())
	upd := fmt.Sprintf(
		"UPDATE %s SET scope_kind = %s, scope_id = %s, version_id = %s, updated_at = %s "+
			"WHERE tenant_id = %s AND object_type = %s AND object_id = %s AND label = %s",
		s.labelsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	r := s.runner(ctx)
	aff, err := r.exec(ctx, upd, l.ScopeKind, l.ScopeID, l.VersionID, ts, l.TenantID, l.ObjectType, l.ObjectID, l.Label)
	if err != nil {
		return err
	}
	if aff > 0 {
		return nil
	}
	ins := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at) VALUES (%s)",
		s.labelsTable(), d.Placeholders(1, 8),
	)
	_, err = r.exec(ctx, ins, l.TenantID, l.ScopeKind, l.ScopeID, l.ObjectType, l.ObjectID, l.Label, l.VersionID, ts)
	if dbport.IsUniqueViolation(err) {
		_, err = r.exec(ctx, upd, l.ScopeKind, l.ScopeID, l.VersionID, ts, l.TenantID, l.ObjectType, l.ObjectID, l.Label)
	}
	return err
}

func (s *Store) GetLabel(ctx context.Context, tenantID, objectType, objectID, label string) (objectversioning.Label, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at FROM %s "+
			"WHERE tenant_id = %s AND object_type = %s AND object_id = %s AND label = %s",
		s.labelsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var l objectversioning.Label
	var rawUpdated any
	err := s.runner(ctx).queryRow(ctx, q, tenantID, objectType, objectID, label).Scan(
		&l.TenantID, &l.ScopeKind, &l.ScopeID, &l.ObjectType, &l.ObjectID, &l.Label, &l.VersionID, &rawUpdated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Label{}, false, nil
	}
	if err != nil {
		return objectversioning.Label{}, false, err
	}
	if ts, err := dbport.ParseTimestamp(rawUpdated); err == nil {
		l.UpdatedAt = ts
	}
	return l, true, nil
}

func (s *Store) ListLabels(ctx context.Context, tenantID, objectType, objectID string) ([]objectversioning.Label, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at FROM %s "+
			"WHERE tenant_id = %s AND object_type = %s AND object_id = %s ORDER BY label ASC",
		s.labelsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := s.runner(ctx).query(ctx, q, tenantID, objectType, objectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]objectversioning.Label, 0)
	for rows.Next() {
		var l objectversioning.Label
		var rawUpdated any
		if err := rows.Scan(&l.TenantID, &l.ScopeKind, &l.ScopeID, &l.ObjectType, &l.ObjectID, &l.Label, &l.VersionID, &rawUpdated); err != nil {
			return nil, err
		}
		if ts, err := dbport.ParseTimestamp(rawUpdated); err == nil {
			l.UpdatedAt = ts
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) InsertPin(ctx context.Context, pin objectversioning.Pin) error {
	d := s.Dialect.Effective()
	q := d.InsertIgnoreSQL(s.pinsTable(), []string{"tenant_id", "scope_kind", "scope_id", "version_id", "holder", "created_at"})
	_, err := s.runner(ctx).exec(ctx, q,
		pin.TenantID, pin.ScopeKind, pin.ScopeID, pin.VersionID, pin.Holder,
		dbport.TimestampParam(d, pin.CreatedAt.UTC()),
	)
	return err
}

func (s *Store) DeletePin(ctx context.Context, tenantID, versionID, holder string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND version_id = %s AND holder = %s",
		s.pinsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
	_, err := s.runner(ctx).exec(ctx, q, tenantID, versionID, holder)
	return err
}

func (s *Store) ListPinnedVersionIDs(ctx context.Context, tenantID string, versionIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(versionIDs) == 0 {
		return out, nil
	}
	d := s.Dialect.Effective()
	args := []any{tenantID}
	for _, id := range versionIDs {
		args = append(args, id)
	}
	q := fmt.Sprintf(
		"SELECT DISTINCT version_id FROM %s WHERE tenant_id = %s AND version_id IN (%s)",
		s.pinsTable(), d.Placeholder(1), d.Placeholders(2, len(versionIDs)),
	)
	rows, err := s.runner(ctx).query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var vid string
		if err := rows.Scan(&vid); err != nil {
			return nil, err
		}
		out[vid] = true
	}
	return out, rows.Err()
}

var _ objectversioning.Store = (*Store)(nil)
