// Package database implements dialect-neutral persistence for
// modules/objectversioning across PostgreSQL (with FORCE RLS), MySQL 8.4, and
// SQLite (migrations 4800004_objectversioning.sql & 4800010_objectversioning_v051.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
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

const inChunkSize = 500

// Store implements objectversioning.Store across PostgreSQL, MySQL, and SQLite.
// Participates in the active UOW Executor when present on ctx; falls back to DB
// only when no UOW is active (uow.ErrRequired).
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

func (s *Store) runner(ctx context.Context) (sqlRunner, error) {
	exec, err := dbport.Current(ctx)
	if err == nil && exec != nil {
		return uowRunner{e: exec}, nil
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return dbRunner{db: s.DB}, nil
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
		ts, err := dbport.ParseTimestamp(rawEff)
		if err != nil {
			return objectversioning.Version{}, err
		}
		v.EffectiveFrom = &ts
	}
	ts, err := dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return objectversioning.Version{}, err
	}
	v.CreatedAt = ts
	return v, nil
}

const versionCols = "id, tenant_id, scope_kind, scope_id, object_type, object_id, number, content, content_hash, effective_from, restored_from_version_id, actor_id, note, created_at"

func (s *Store) InsertVersion(ctx context.Context, v objectversioning.Version) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	var effParam any
	if v.EffectiveFrom != nil {
		effParam = dbport.TimestampParam(d, v.EffectiveFrom.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		s.versionsTable(), versionCols, d.Placeholders(1, 14),
	)
	_, err = r.exec(ctx, q,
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

func (s *Store) GetLatestVersion(ctx context.Context, owner scope.ScopeRef, objectType, objectID string) (objectversioning.Version, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s ORDER BY number DESC LIMIT 1",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	v, err := scanVersion(r.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, objectType, objectID))
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Version{}, false, nil
	}
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	return v, true, nil
}

func (s *Store) GetVersionByID(ctx context.Context, owner scope.ScopeRef, versionID string) (objectversioning.Version, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	v, err := scanVersion(r.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, versionID))
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Version{}, false, nil
	}
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	return v, true, nil
}

func (s *Store) ListVersions(ctx context.Context, owner scope.ScopeRef, objectType, objectID string) ([]objectversioning.Version, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s ORDER BY number DESC",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := r.query(ctx, q, owner.TenantID, owner.Kind, owner.ID, objectType, objectID)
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

// ListVersionsPage pages object versions in SQL ordered by number DESC.
func (s *Store) ListVersionsPage(ctx context.Context, q objectversioning.VersionPageQuery) ([]objectversioning.Version, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Owner) != nil ||
		strings.TrimSpace(q.ObjectType) == "" || strings.TrimSpace(q.ObjectID) == "" {
		return nil, 0, objectversioning.ErrInvalid
	}
	r, err := s.runner(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", q.Owner.TenantID).
		Eq("scope_kind", q.Owner.Kind).
		Eq("scope_id", q.Owner.ID).
		Eq("object_type", q.ObjectType).
		Eq("object_id", q.ObjectID)
	countWhere, countArgs, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := r.queryRow(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.versionsTable(), countWhere), countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if q.AfterNumber != nil {
		wb.KeysetAfter(dbport.KeysetBound{Field: "number", Desc: true, Value: *q.AfterNumber})
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY number DESC LIMIT %s",
		versionCols, s.versionsTable(), whereSQL, d.Placeholder(len(args)+1))
	args = append(args, q.Limit)
	if q.Offset > 0 {
		query += " OFFSET " + d.Placeholder(len(args)+1)
		args = append(args, q.Offset)
	}
	rows, err := r.query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]objectversioning.Version, 0, q.Limit)
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}

var _ objectversioning.PagedStore = (*Store)(nil)

func (s *Store) GetAsOf(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, at time.Time) (objectversioning.Version, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND effective_from IS NOT NULL AND effective_from <= %s "+
			"ORDER BY effective_from DESC, number DESC LIMIT 1",
		versionCols, s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	v, err := scanVersion(r.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, objectType, objectID, dbport.TimestampParam(d, at.UTC())))
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Version{}, false, nil
	}
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	return v, true, nil
}

// DeleteVersion atomically deletes versionID ONLY if it belongs to owner, has
// effective_from IS NULL, has no labels, has no pins, and is strictly older
// than the latest version number for the same object.
func (s *Store) DeleteVersion(ctx context.Context, owner scope.ScopeRef, versionID string) (bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return false, err
	}
	d := s.Dialect.Effective()
	vTbl := s.versionsTable()
	q := fmt.Sprintf(
		"DELETE FROM %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s "+
			"AND effective_from IS NULL "+
			"AND NOT EXISTS (SELECT 1 FROM %s l WHERE l.tenant_id = %s AND l.scope_kind = %s AND l.scope_id = %s AND l.version_id = %s) "+
			"AND NOT EXISTS (SELECT 1 FROM %s p WHERE p.tenant_id = %s AND p.scope_kind = %s AND p.scope_id = %s AND p.version_id = %s) "+
			"AND number < (SELECT max_num FROM (SELECT MAX(v2.number) AS max_num FROM %s v2 "+
			"INNER JOIN %s v1 ON v2.tenant_id = v1.tenant_id AND v2.scope_kind = v1.scope_kind AND v2.scope_id = v1.scope_id AND v2.object_type = v1.object_type AND v2.object_id = v1.object_id "+
			"WHERE v1.tenant_id = %s AND v1.scope_kind = %s AND v1.scope_id = %s AND v1.id = %s) AS _m)",
		vTbl,
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		s.labelsTable(), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
		s.pinsTable(), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12),
		vTbl, vTbl,
		d.Placeholder(13), d.Placeholder(14), d.Placeholder(15), d.Placeholder(16),
	)
	aff, err := r.exec(ctx, q,
		owner.TenantID, owner.Kind, owner.ID, versionID,
		owner.TenantID, owner.Kind, owner.ID, versionID,
		owner.TenantID, owner.Kind, owner.ID, versionID,
		owner.TenantID, owner.Kind, owner.ID, versionID,
	)
	if err != nil {
		return false, err
	}
	return aff > 0, nil
}

func (s *Store) UpsertLabel(ctx context.Context, l objectversioning.Label) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, l.UpdatedAt.UTC())
	args := []any{l.TenantID, l.ScopeKind, l.ScopeID, l.ObjectType, l.ObjectID, l.Label, l.VersionID, ts}
	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE version_id = %s, updated_at = %s",
			s.labelsTable(), d.Placeholders(1, 8), d.Placeholder(9), d.Placeholder(10),
		)
		args = append(args, l.VersionID, ts)
	default:
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id, object_type, object_id, label) "+
				"DO UPDATE SET version_id = EXCLUDED.version_id, updated_at = EXCLUDED.updated_at",
			s.labelsTable(), d.Placeholders(1, 8),
		)
	}
	_, err = r.exec(ctx, q, args...)
	return err
}

func (s *Store) GetLabel(ctx context.Context, owner scope.ScopeRef, objectType, objectID, label string) (objectversioning.Label, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return objectversioning.Label{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at FROM %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND label = %s",
		s.labelsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	var l objectversioning.Label
	var rawUpdated any
	err = r.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, objectType, objectID, label).Scan(
		&l.TenantID, &l.ScopeKind, &l.ScopeID, &l.ObjectType, &l.ObjectID, &l.Label, &l.VersionID, &rawUpdated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return objectversioning.Label{}, false, nil
	}
	if err != nil {
		return objectversioning.Label{}, false, err
	}
	ts, err := dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return objectversioning.Label{}, false, err
	}
	l.UpdatedAt = ts
	return l, true, nil
}

func (s *Store) ListLabels(ctx context.Context, owner scope.ScopeRef, objectType, objectID string) ([]objectversioning.Label, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at FROM %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s ORDER BY label ASC",
		s.labelsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := r.query(ctx, q, owner.TenantID, owner.Kind, owner.ID, objectType, objectID)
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
		ts, err := dbport.ParseTimestamp(rawUpdated)
		if err != nil {
			return nil, err
		}
		l.UpdatedAt = ts
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) InsertPin(ctx context.Context, pin objectversioning.Pin) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := d.InsertIgnoreSQL(s.pinsTable(), []string{"tenant_id", "scope_kind", "scope_id", "version_id", "holder", "created_at"})
	_, err = r.exec(ctx, q,
		pin.TenantID, pin.ScopeKind, pin.ScopeID, pin.VersionID, pin.Holder,
		dbport.TimestampParam(d, pin.CreatedAt.UTC()),
	)
	return err
}

func (s *Store) DeletePin(ctx context.Context, owner scope.ScopeRef, versionID, holder string) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND version_id = %s AND holder = %s",
		s.pinsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5))
	_, err = r.exec(ctx, q, owner.TenantID, owner.Kind, owner.ID, versionID, holder)
	return err
}

func (s *Store) ListPinnedVersionIDs(ctx context.Context, owner scope.ScopeRef, versionIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(versionIDs) == 0 {
		return out, nil
	}
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	for start := 0; start < len(versionIDs); start += inChunkSize {
		end := min(start+inChunkSize, len(versionIDs))
		chunk := versionIDs[start:end]
		args := make([]any, 0, 3+len(chunk))
		args = append(args, owner.TenantID, owner.Kind, owner.ID)
		for _, id := range chunk {
			args = append(args, id)
		}
		q := fmt.Sprintf(
			"SELECT DISTINCT version_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND version_id IN (%s)",
			s.pinsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholders(4, len(chunk)),
		)
		rows, err := r.query(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var vid string
			if err := rows.Scan(&vid); err != nil {
				rows.Close()
				return nil, err
			}
			out[vid] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

var _ objectversioning.Store = (*Store)(nil)
