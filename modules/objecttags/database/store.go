// Package database implements dialect-neutral persistence for modules/objecttags
// across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migration 4800003_objecttags.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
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

// MigrationsFor returns the objecttags SQL migrations for engine.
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

// Store implements objecttags.Store across PostgreSQL, MySQL, and SQLite.
// When an active UOW database.Executor is present on ctx, Store automatically
// participates in the caller's UOW transaction; otherwise it falls back to DB
// only when no UOW is active (uow.ErrRequired).
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral objecttags Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, objecttags.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) tagsTable() string { return s.Dialect.Effective().Table("pangolin_objecttags", "tags") }
func (s *Store) linksTable() string {
	return s.Dialect.Effective().Table("pangolin_objecttags", "links")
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

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, "!", "!!")
	s = strings.ReplaceAll(s, "%", "!%")
	return strings.ReplaceAll(s, "_", "!_")
}

func (s *Store) CreateTag(ctx context.Context, tag objecttags.Tag) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, name, normalized_name, extra_json, created_at, updated_at) VALUES (%s)",
		s.tagsTable(), d.Placeholders(1, 9),
	)
	_, err = r.exec(ctx, q,
		tag.ID, tag.TenantID, tag.ScopeKind, tag.ScopeID,
		tag.Name, tag.NormalizedName, string(tag.Extra),
		dbport.TimestampParam(d, tag.CreatedAt), dbport.TimestampParam(d, tag.UpdatedAt),
	)
	if dbport.IsUniqueViolation(err) {
		return objecttags.ErrConflict
	}
	return err
}

func (s *Store) UpdateTag(ctx context.Context, tag objecttags.Tag) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET name = %s, normalized_name = %s, extra_json = %s, updated_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.tagsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	aff, err := r.exec(ctx, q,
		tag.Name, tag.NormalizedName, string(tag.Extra), dbport.TimestampParam(d, tag.UpdatedAt),
		tag.ID, tag.TenantID, tag.ScopeKind, tag.ScopeID,
	)
	if dbport.IsUniqueViolation(err) {
		return objecttags.ErrConflict
	}
	if err != nil {
		return err
	}
	if aff == 0 {
		// MySQL reports 0 rows affected when updated columns match existing values.
		owner := scope.ScopeRef{TenantID: tag.TenantID, Kind: tag.ScopeKind, ID: tag.ScopeID}
		_, found, gErr := s.GetTag(ctx, owner, tag.ID)
		if gErr != nil {
			return gErr
		}
		if !found {
			return objecttags.ErrNotFound
		}
	}
	return nil
}

func scanTag(r dbport.Row) (objecttags.Tag, error) {
	var t objecttags.Tag
	var extraStr string
	var rawCreated, rawUpdated any
	if err := r.Scan(
		&t.ID, &t.TenantID, &t.ScopeKind, &t.ScopeID,
		&t.Name, &t.NormalizedName, &extraStr, &rawCreated, &rawUpdated,
	); err != nil {
		return objecttags.Tag{}, err
	}
	if extraStr != "" {
		t.Extra = json.RawMessage(extraStr)
	}
	created, err := dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return objecttags.Tag{}, err
	}
	t.CreatedAt = created
	updated, err := dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return objecttags.Tag{}, err
	}
	t.UpdatedAt = updated
	return t, nil
}

func (s *Store) GetTag(ctx context.Context, owner scope.ScopeRef, id string) (objecttags.Tag, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return objecttags.Tag{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, name, normalized_name, extra_json, created_at, updated_at FROM %s "+
			"WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.tagsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	tag, err := scanTag(r.queryRow(ctx, q, id, owner.TenantID, owner.Kind, owner.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return objecttags.Tag{}, false, nil
	}
	if err != nil {
		return objecttags.Tag{}, false, err
	}
	return tag, true, nil
}

func (s *Store) ListTags(ctx context.Context, owner scope.ScopeRef, query string) ([]objecttags.Tag, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	args := []any{owner.TenantID, owner.Kind, owner.ID}
	where := fmt.Sprintf("tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
	if q := strings.ToLower(strings.TrimSpace(query)); q != "" {
		where += fmt.Sprintf(" AND normalized_name LIKE %s ESCAPE '!'", d.Placeholder(4))
		args = append(args, "%"+escapeLike(q)+"%")
	}
	sqlText := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, name, normalized_name, extra_json, created_at, updated_at FROM %s WHERE %s ORDER BY normalized_name ASC",
		s.tagsTable(), where,
	)
	rows, err := r.query(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]objecttags.Tag, 0)
	for rows.Next() {
		tag, err := scanTag(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tag)
	}
	return out, rows.Err()
}

func (s *Store) withWriteTx(ctx context.Context, fn func(exec func(string, ...any) (int64, error)) error) error {
	exec, err := dbport.Current(ctx)
	if err == nil && exec != nil {
		return fn(func(q string, args ...any) (int64, error) {
			res, e := exec.Exec(ctx, q, args...)
			return res.RowsAffected, e
		})
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return err
	}
	//archguard:allow-raw-sql reason=atomic multi-statement objecttags write when invoked outside an existing UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(func(q string, args ...any) (int64, error) {
		res, e := tx.ExecContext(ctx, q, args...)
		if e != nil {
			return 0, e
		}
		aff, _ := res.RowsAffected()
		return aff, nil
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteTagCascade(ctx context.Context, owner scope.ScopeRef, id string) error {
	d := s.Dialect.Effective()
	delLinks := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND tag_id = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	delTag := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.tagsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	return s.withWriteTx(ctx, func(exec func(string, ...any) (int64, error)) error {
		if _, err := exec(delLinks, owner.TenantID, owner.Kind, owner.ID, id); err != nil {
			return err
		}
		aff, err := exec(delTag, owner.TenantID, owner.Kind, owner.ID, id)
		if err != nil {
			return err
		}
		if aff == 0 {
			return objecttags.ErrNotFound
		}
		return nil
	})
}

func (s *Store) AssignLinks(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, tagIDs []string, at time.Time) error {
	if len(tagIDs) == 0 {
		return nil
	}
	d := s.Dialect.Effective()
	insSQL := d.InsertIgnoreSQL(s.linksTable(), []string{"tenant_id", "scope_kind", "scope_id", "object_type", "object_id", "tag_id", "created_at"})
	ts := dbport.TimestampParam(d, at)
	return s.withWriteTx(ctx, func(exec func(string, ...any) (int64, error)) error {
		for _, tid := range tagIDs {
			if _, err := exec(insSQL, owner.TenantID, owner.Kind, owner.ID, objectType, objectID, tid, ts); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) UnassignLinks(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, tagIDs []string) error {
	if len(tagIDs) == 0 {
		return nil
	}
	d := s.Dialect.Effective()
	return s.withWriteTx(ctx, func(exec func(string, ...any) (int64, error)) error {
		for start := 0; start < len(tagIDs); start += inChunkSize {
			chunk := tagIDs[start:min(start+inChunkSize, len(tagIDs))]
			args := make([]any, 0, 5+len(chunk))
			args = append(args, owner.TenantID, owner.Kind, owner.ID, objectType, objectID)
			for _, tid := range chunk {
				args = append(args, tid)
			}
			q := fmt.Sprintf(
				"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND tag_id IN (%s)",
				s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
				d.Placeholders(6, len(chunk)),
			)
			if _, err := exec(q, args...); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ReplaceLinks(ctx context.Context, owner scope.ScopeRef, objectType, objectID string, tagIDs []string, at time.Time) error {
	d := s.Dialect.Effective()
	delSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	insSQL := d.InsertIgnoreSQL(s.linksTable(), []string{"tenant_id", "scope_kind", "scope_id", "object_type", "object_id", "tag_id", "created_at"})
	ts := dbport.TimestampParam(d, at)

	return s.withWriteTx(ctx, func(exec func(string, ...any) (int64, error)) error {
		if _, err := exec(delSQL, owner.TenantID, owner.Kind, owner.ID, objectType, objectID); err != nil {
			return err
		}
		for _, tid := range tagIDs {
			if _, err := exec(insSQL, owner.TenantID, owner.Kind, owner.ID, objectType, objectID, tid, ts); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) BatchTagsForObjects(ctx context.Context, owner scope.ScopeRef, objectType string, objectIDs []string) (map[string][]objecttags.Tag, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	out := make(map[string][]objecttags.Tag, len(objectIDs))
	for _, id := range objectIDs {
		out[id] = []objecttags.Tag{}
	}
	if len(objectIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(objectIDs); start += inChunkSize {
		chunk := objectIDs[start:min(start+inChunkSize, len(objectIDs))]
		args := make([]any, 0, 4+len(chunk))
		args = append(args, owner.TenantID, owner.Kind, owner.ID, objectType)
		for _, id := range chunk {
			args = append(args, id)
		}
		q := fmt.Sprintf(
			"SELECT l.object_id, t.id, t.tenant_id, t.scope_kind, t.scope_id, t.name, t.normalized_name, t.extra_json, t.created_at, t.updated_at "+
				"FROM %s l INNER JOIN %s t ON t.id = l.tag_id AND t.tenant_id = l.tenant_id AND t.scope_kind = l.scope_kind AND t.scope_id = l.scope_id "+
				"WHERE l.tenant_id = %s AND l.scope_kind = %s AND l.scope_id = %s AND l.object_type = %s AND l.object_id IN (%s) "+
				"ORDER BY l.object_id ASC, t.normalized_name ASC",
			s.linksTable(), s.tagsTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			d.Placeholders(5, len(chunk)),
		)
		rows, err := r.query(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var oid string
			var t objecttags.Tag
			var extraStr string
			var rawCreated, rawUpdated any
			if err := rows.Scan(
				&oid, &t.ID, &t.TenantID, &t.ScopeKind, &t.ScopeID,
				&t.Name, &t.NormalizedName, &extraStr, &rawCreated, &rawUpdated,
			); err != nil {
				rows.Close()
				return nil, err
			}
			if extraStr != "" {
				t.Extra = json.RawMessage(extraStr)
			}
			created, err := dbport.ParseTimestamp(rawCreated)
			if err != nil {
				rows.Close()
				return nil, err
			}
			t.CreatedAt = created
			updated, err := dbport.ParseTimestamp(rawUpdated)
			if err != nil {
				rows.Close()
				return nil, err
			}
			t.UpdatedAt = updated
			out[oid] = append(out[oid], t)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func dedupStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func (s *Store) FindObjectsByTags(ctx context.Context, owner scope.ScopeRef, objectType string, tagIDs []string, mode objecttags.MatchMode) ([]string, error) {
	if len(tagIDs) == 0 {
		return nil, nil
	}
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	uniqueTags := dedupStrings(tagIDs)
	d := s.Dialect.Effective()

	queryChunk := func(chunk []string) ([]string, error) {
		args := make([]any, 0, 5+len(chunk))
		args = append(args, owner.TenantID, owner.Kind, owner.ID, objectType)
		for _, tid := range chunk {
			args = append(args, tid)
		}
		var q string
		if mode == objecttags.MatchAllOf {
			args = append(args, len(chunk))
			q = fmt.Sprintf(
				"SELECT object_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND tag_id IN (%s) "+
					"GROUP BY object_id HAVING COUNT(DISTINCT tag_id) = %s ORDER BY object_id ASC",
				s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
				d.Placeholders(5, len(chunk)), d.Placeholder(5+len(chunk)),
			)
		} else {
			q = fmt.Sprintf(
				"SELECT DISTINCT object_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND tag_id IN (%s) "+
					"ORDER BY object_id ASC",
				s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
				d.Placeholders(5, len(chunk)),
			)
		}
		rows, err := r.query(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		var chunkIDs []string
		for rows.Next() {
			var oid string
			if err := rows.Scan(&oid); err != nil {
				rows.Close()
				return nil, err
			}
			chunkIDs = append(chunkIDs, oid)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		return chunkIDs, nil
	}

	if len(uniqueTags) <= inChunkSize {
		return queryChunk(uniqueTags)
	}

	if mode == objecttags.MatchAllOf {
		var current map[string]struct{}
		for start := 0; start < len(uniqueTags); start += inChunkSize {
			chunk := uniqueTags[start:min(start+inChunkSize, len(uniqueTags))]
			chunkIDs, err := queryChunk(chunk)
			if err != nil {
				return nil, err
			}
			if current == nil {
				current = make(map[string]struct{}, len(chunkIDs))
				for _, id := range chunkIDs {
					current[id] = struct{}{}
				}
			} else {
				next := make(map[string]struct{}, len(chunkIDs))
				for _, id := range chunkIDs {
					if _, ok := current[id]; ok {
						next[id] = struct{}{}
					}
				}
				current = next
			}
			if len(current) == 0 {
				return nil, nil
			}
		}
		ids := make([]string, 0, len(current))
		for id := range current {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids, nil
	}

	seen := map[string]struct{}{}
	for start := 0; start < len(uniqueTags); start += inChunkSize {
		chunk := uniqueTags[start:min(start+inChunkSize, len(uniqueTags))]
		chunkIDs, err := queryChunk(chunk)
		if err != nil {
			return nil, err
		}
		for _, id := range chunkIDs {
			seen[id] = struct{}{}
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Store) TagImpact(ctx context.Context, owner scope.ScopeRef, tagID string) ([]objecttags.ImpactItem, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT object_type, COUNT(*) FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND tag_id = %s "+
			"GROUP BY object_type ORDER BY object_type ASC",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := r.query(ctx, q, owner.TenantID, owner.Kind, owner.ID, tagID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]objecttags.ImpactItem, 0)
	for rows.Next() {
		var it objecttags.ImpactItem
		if err := rows.Scan(&it.ObjectType, &it.Count); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) ListLinkedObjectIDs(ctx context.Context, owner scope.ScopeRef, objectType string) ([]string, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT DISTINCT object_id FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s ORDER BY object_id ASC",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := r.query(ctx, q, owner.TenantID, owner.Kind, owner.ID, objectType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) DeleteLinksForObjects(ctx context.Context, owner scope.ScopeRef, objectType string, objectIDs []string) (int, error) {
	if len(objectIDs) == 0 {
		return 0, nil
	}
	d := s.Dialect.Effective()
	var total int64
	err := s.withWriteTx(ctx, func(exec func(string, ...any) (int64, error)) error {
		for start := 0; start < len(objectIDs); start += inChunkSize {
			chunk := objectIDs[start:min(start+inChunkSize, len(objectIDs))]
			args := make([]any, 0, 4+len(chunk))
			args = append(args, owner.TenantID, owner.Kind, owner.ID, objectType)
			for _, id := range chunk {
				args = append(args, id)
			}
			q := fmt.Sprintf(
				"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id IN (%s)",
				s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
				d.Placeholders(5, len(chunk)),
			)
			aff, err := exec(q, args...)
			if err != nil {
				return err
			}
			total += aff
		}
		return nil
	})
	return int(total), err
}

var _ objecttags.Store = (*Store)(nil)
