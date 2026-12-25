// Package database implements dialect-neutral persistence for modules/objectmetadata
// across PostgreSQL (FORCE RLS), MySQL 8.4 (utf8mb4_bin), and SQLite (4960004).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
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

// MigrationsFor returns the objectmetadata SQL migrations for engine.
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

// Store implements objectmetadata.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB       *sql.DB
	Dialect  dbport.Dialect
	Registry *objectmetadata.Registry
	Clock    clock.Clock
}

var _ objectmetadata.Store = (*Store)(nil)

// NewStore creates a validated objectmetadata Store.
func NewStore(db *sql.DB, dialect dbport.Dialect, registry *objectmetadata.Registry, clk clock.Clock) (*Store, error) {
	if db == nil || registry == nil {
		return nil, objectmetadata.ErrInvalid
	}
	return &Store{
		DB:       db,
		Dialect:  dialect.Effective(),
		Registry: registry,
		Clock:    clock.Effective(clk),
	}, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.Clock).Now().UTC() }
func (s *Store) table() string  { return s.Dialect.Effective().Table("pangolin_objectmetadata", "entries") }

func (s *Store) readExec(ctx context.Context) (func(string, ...any) dbport.Row, func(string, ...any) (dbport.Rows, error), error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return func(q string, args ...any) dbport.Row { return ex.QueryRow(ctx, q, args...) },
			func(q string, args ...any) (dbport.Rows, error) { return ex.Query(ctx, q, args...) }, nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, nil, err
	}
	return func(q string, args ...any) dbport.Row { return s.DB.QueryRowContext(ctx, q, args...) },
		func(q string, args ...any) (dbport.Rows, error) {
			rows, err := s.DB.QueryContext(ctx, q, args...)
			if err != nil {
				return nil, err
			}
			return stdRows{rows}, nil
		}, nil
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func (s *Store) upsert(ctx context.Context, ex dbport.Executor, b scope.ScopeBinding, objectType, objectID, namespace, key, val string, now time.Time) error {
	d := s.Dialect.Effective()
	tbl := s.table()
	ts := dbport.TimestampParam(d, now)
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key, meta_value, updated_by, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE meta_value = VALUES(meta_value), updated_by = VALUES(updated_by), updated_at = VALUES(updated_at)",
			tbl, d.Placeholders(1, 10),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key, meta_value, updated_by, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key) DO UPDATE SET meta_value = EXCLUDED.meta_value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at",
			tbl, d.Placeholders(1, 10),
		)
	}
	_, err := ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType, objectID, namespace, key, val, b.Principal.ID, ts)
	if dbport.IsUniqueViolation(err) {
		return objectmetadata.ErrConflict
	}
	return err
}

func (s *Store) Set(ctx context.Context, objectType, objectID, namespace, key, value string) error {
	return s.SetBatch(ctx, objectType, objectID, namespace, map[string]string{key: value})
}

func (s *Store) SetBatch(ctx context.Context, objectType, objectID, namespace string, kv map[string]string) error {
	if err := objectmetadata.ValidateObjectID(objectID); err != nil {
		return err
	}
	if len(kv) == 0 {
		return objectmetadata.ErrInvalid
	}
	def, ok := s.Registry.Lookup(namespace)
	if !ok {
		return objectmetadata.ErrUnregistered
	}
	if len(kv) > def.MaxBatchSize {
		return objectmetadata.ErrLimitExceed
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	normalized := make(map[string]string, len(kv))
	for k, v := range kv {
		nv, err := s.Registry.ValidateAndNormalize(objectType, namespace, k, v)
		if err != nil {
			return err
		}
		normalized[k] = nv
	}
	// Enforce MaxKeysPerObject.
	d := s.Dialect.Effective()
	existingQ := fmt.Sprintf(
		"SELECT meta_key FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND namespace = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	rows, err := ex.Query(ctx, existingQ, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType, objectID, namespace)
	if err != nil {
		return err
	}
	keySet := map[string]struct{}{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		keySet[k] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for k := range normalized {
		keySet[k] = struct{}{}
	}
	if len(keySet) > def.MaxKeysPerObject {
		return objectmetadata.ErrLimitExceed
	}
	now := s.now()
	keys := slices.Sorted(maps.Keys(normalized))
	for _, k := range keys {
		if err := s.upsert(ctx, ex, b, objectType, objectID, namespace, k, normalized[k], now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Get(ctx context.Context, objectType, objectID, namespace, key string) (objectmetadata.Entry, bool, error) {
	if err := objectmetadata.ValidateObjectID(objectID); err != nil {
		return objectmetadata.Entry{}, false, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return objectmetadata.Entry{}, false, scope.ErrDenied
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return objectmetadata.Entry{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key, meta_value, updated_by, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND namespace = %s AND meta_key = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	e, err := scanEntry(qr(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType, objectID, namespace, key))
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return objectmetadata.Entry{}, false, nil
	}
	if err != nil {
		return objectmetadata.Entry{}, false, err
	}
	return e, true, nil
}

func (s *Store) Delete(ctx context.Context, objectType, objectID, namespace, key string) error {
	if err := objectmetadata.ValidateObjectID(objectID); err != nil {
		return err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND namespace = %s AND meta_key = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	_, err = ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType, objectID, namespace, key)
	return err
}

func (s *Store) ListForObject(ctx context.Context, objectType, objectID string, namespaces ...string) ([]objectmetadata.Entry, error) {
	res, err := s.BatchLookup(ctx, objectType, []string{objectID}, namespaces...)
	if err != nil {
		return nil, err
	}
	return res[objectID], nil
}

// BatchLookup fetches entries for an entire page of objectIDs in one SQL query (zero N+1).
func (s *Store) BatchLookup(ctx context.Context, objectType string, objectIDs []string, namespaces ...string) (map[string][]objectmetadata.Entry, error) {
	out := make(map[string][]objectmetadata.Entry, len(objectIDs))
	if len(objectIDs) == 0 {
		return out, nil
	}
	for _, id := range objectIDs {
		if err := objectmetadata.ValidateObjectID(id); err != nil {
			return nil, err
		}
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	args := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType}
	idx := 5
	idPHs := make([]string, len(objectIDs))
	for i, id := range objectIDs {
		idPHs[i] = d.Placeholder(idx)
		args = append(args, id)
		idx++
	}
	where := fmt.Sprintf("tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id IN (%s)",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), strings.Join(idPHs, ","))
	if len(namespaces) > 0 {
		nsPHs := make([]string, len(namespaces))
		for i, ns := range namespaces {
			nsPHs[i] = d.Placeholder(idx)
			args = append(args, ns)
			idx++
		}
		where += fmt.Sprintf(" AND namespace IN (%s)", strings.Join(nsPHs, ","))
	}
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key, meta_value, updated_by, updated_at FROM %s WHERE %s ORDER BY object_id, namespace, meta_key",
		s.table(), where,
	)
	rows, err := qfn(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out[e.ObjectID] = append(out[e.ObjectID], e)
	}
	return out, rows.Err()
}

// ListByNamespace enforces mandatory namespace filtering to prevent full-table scans.
func (s *Store) ListByNamespace(ctx context.Context, objectType, namespace string, limit, offset int) ([]objectmetadata.Entry, error) {
	if !objectmetadata.ValidDottedName(objectType) || !objectmetadata.ValidDottedName(namespace) {
		return nil, objectmetadata.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key, meta_value, updated_by, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND namespace = %s ORDER BY object_id, meta_key LIMIT %s OFFSET %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	rows, err := qfn(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType, namespace, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []objectmetadata.Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) GetUsage(ctx context.Context, objectType string) ([]objectmetadata.UsageStat, error) {
	if !objectmetadata.ValidDottedName(objectType) {
		return nil, objectmetadata.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT namespace, meta_key, COUNT(*) FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s GROUP BY namespace, meta_key ORDER BY namespace, meta_key",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := qfn(q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []objectmetadata.UsageStat
	for rows.Next() {
		var st objectmetadata.UsageStat
		if err := rows.Scan(&st.Namespace, &st.Key, &st.Count); err != nil {
			return nil, err
		}
		def, declared := s.Registry.Lookup(st.Namespace)
		if !declared {
			st.Undeclared = true
		} else if _, ok := def.Keys[st.Key]; !ok && !def.AllowUndeclaredKeys {
			st.Undeclared = true
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// PurgeOrphans removes metadata rows for objectType whose object_id is not in existingIDs.
func (s *Store) PurgeOrphans(ctx context.Context, objectType string, existingIDs []string) (int64, error) {
	if !objectmetadata.ValidDottedName(objectType) {
		return 0, objectmetadata.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	if len(existingIDs) == 0 {
		q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		res, err := ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType)
		return res.RowsAffected, err
	}
	args := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, objectType}
	phs := make([]string, len(existingIDs))
	for i, id := range existingIDs {
		phs[i] = d.Placeholder(5 + i)
		args = append(args, id)
	}
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id NOT IN (%s)",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), strings.Join(phs, ","))
	res, err := ex.Exec(ctx, q, args...)
	return res.RowsAffected, err
}

func scanEntry(r interface{ Scan(...any) error }) (objectmetadata.Entry, error) {
	var e objectmetadata.Entry
	var rawAt any
	if err := r.Scan(&e.TenantID, &e.ScopeKind, &e.ScopeID, &e.ObjectType, &e.ObjectID, &e.Namespace, &e.Key, &e.Value, &e.UpdatedBy, &rawAt); err != nil {
		return objectmetadata.Entry{}, err
	}
	at, err := dbport.ParseTimestamp(rawAt)
	if err != nil {
		return objectmetadata.Entry{}, err
	}
	e.UpdatedAt = at
	return e, nil
}
