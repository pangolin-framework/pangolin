// Package database implements dialect-neutral storage for modules/filemanagement
// across PostgreSQL (FORCE RLS), MySQL 8.4 (utf8mb4_bin), and SQLite (4960008).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"time"

	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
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

type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ fm.Store = (*Store)(nil)
var _ fm.CleanupStore = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fm.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) entriesTbl() string {
	return s.Dialect.Effective().Table("pangolin_filemanagement", "entries")
}
func (s *Store) quotasTbl() string {
	return s.Dialect.Effective().Table("pangolin_filemanagement", "quotas")
}
func (s *Store) resTbl() string {
	return s.Dialect.Effective().Table("pangolin_filemanagement", "reservations")
}

func nullStr(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

func (s *Store) lockSuffix() string {
	if s.Dialect.Effective().Engine == dbport.EngineSQLite {
		return ""
	}
	return " FOR UPDATE"
}

func (s *Store) verifyParentDir(ctx context.Context, tenantID, scopeKind, scopeID, parentID string) error {
	if strings.TrimSpace(parentID) == "" {
		return nil
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT kind, deleted_at, state FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var kindStr, stateStr string
	var rawDel any
	if err := ex.QueryRow(ctx, q, tenantID, scopeKind, scopeID, parentID).Scan(&kindStr, &rawDel, &stateStr); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return fm.ErrNotFound
		}
		return err
	}
	if fm.EntryKind(kindStr) != fm.KindDirectory || rawDel != nil || fm.EntryState(stateStr) != fm.StateReady {
		return fm.ErrNotFound
	}
	return nil
}

func (s *Store) CreateDirectory(ctx context.Context, e fm.Entry) error {
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok && (b.Ref.TenantID != e.TenantID || b.Ref.Kind != e.ScopeKind || b.Ref.ID != e.ScopeID) {
		return scope.ErrDenied
	}
	if err := s.verifyParentDir(ctx, e.TenantID, e.ScopeKind, e.ScopeID, e.ParentID); err != nil {
		return err
	}
	if _, exists, err := s.findActiveByNameForScope(ctx, e.TenantID, e.ScopeKind, e.ScopeID, e.ParentID, e.NormalizedName); err != nil {
		return err
	} else if exists {
		return fm.ErrConflict
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, e.CreatedAt.UTC())
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, active_name_key, storage_key, content_type, size_bytes, sha256, state, created_by, version, created_at, updated_at) VALUES (%s)",
		s.entriesTbl(), d.Placeholders(1, 18),
	)
	_, err = ex.Exec(ctx, q, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, string(fm.KindDirectory), nullStr(e.ParentID), e.Name, e.NormalizedName, fm.ActiveNameKey(e.ParentID, e.Name), "", "", int64(0), "", string(fm.StateReady), e.CreatedBy, e.Version, ts, ts)
	if dbport.IsUniqueViolation(err) {
		return fm.ErrConflict
	}
	return err
}

func (s *Store) GetEntry(ctx context.Context, id string) (fm.Entry, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return fm.Entry{}, false, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var row dbport.Row
	if ex, err := dbport.Current(ctx); err == nil {
		row = ex.QueryRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	} else if errors.Is(err, uow.ErrRequired) {
		row = s.DB.QueryRowContext(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	} else {
		return fm.Entry{}, false, err
	}
	e, err := scanEntry(row)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return fm.Entry{}, false, nil
	}
	if err != nil {
		return fm.Entry{}, false, err
	}
	return e, true, nil
}

func (s *Store) ListChildren(ctx context.Context, parentID string) ([]fm.Entry, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	var q string
	var args []any
	if parentID == "" {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND parent_id IS NULL AND deleted_at IS NULL AND state = 'ready' ORDER BY kind DESC, normalized_name ASC",
			s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		args = []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID}
	} else {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND parent_id = %s AND deleted_at IS NULL AND state = 'ready' ORDER BY kind DESC, normalized_name ASC",
			s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		args = []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, parentID}
	}
	return s.queryEntries(ctx, q, args...)
}

func (s *Store) queryCount(ctx context.Context, q string, args ...any) (int64, error) {
	var row dbport.Row
	if ex, eErr := dbport.Current(ctx); eErr == nil {
		row = ex.QueryRow(ctx, q, args...)
	} else if errors.Is(eErr, uow.ErrRequired) {
		row = s.DB.QueryRowContext(ctx, q, args...)
	} else {
		return 0, eErr
	}
	var total int64
	return total, row.Scan(&total)
}

// ListChildrenPage pages active directory children in SQL ordered by
// (kind DESC, normalized_name ASC, id ASC).
func (s *Store) ListChildrenPage(ctx context.Context, q fm.ChildrenPageQuery) ([]fm.Entry, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 {
		return nil, 0, fm.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, 0, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", b.Ref.TenantID).
		Eq("scope_kind", b.Ref.Kind).
		Eq("scope_id", b.Ref.ID)
	if q.ParentID == "" {
		wb.IsNull("parent_id")
	} else {
		wb.Eq("parent_id", q.ParentID)
	}
	wb.IsNull("deleted_at").Eq("state", "ready")
	countWhere, countArgs, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	total, err := s.queryCount(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.entriesTbl(), countWhere), countArgs...)
	if err != nil {
		return nil, 0, err
	}
	if q.After != nil {
		wb.KeysetAfter(
			dbport.KeysetBound{Field: "kind", Desc: true, Value: string(q.After.Kind)},
			dbport.KeysetBound{Field: "normalized_name", Desc: false, Value: q.After.NormalizedName},
			dbport.KeysetBound{Field: "id", Desc: false, Value: q.After.ID},
		)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE %s ORDER BY kind DESC, normalized_name ASC, id ASC LIMIT %s",
		s.entriesTbl(), whereSQL, d.Placeholder(len(args)+1),
	)
	args = append(args, q.Limit)
	if q.Offset > 0 {
		query += " OFFSET " + d.Placeholder(len(args)+1)
		args = append(args, q.Offset)
	}
	items, err := s.queryEntries(ctx, query, args...)
	return items, total, err
}

// ListTrashPage pages trashed entries in SQL ordered by (deleted_batch_at DESC, id ASC).
// When RootsOnly is true, child rows whose parent shares the exact same
// deleted_batch_at are excluded in SQL via NOT EXISTS (portable across PG/MySQL/SQLite).
func (s *Store) ListTrashPage(ctx context.Context, q fm.TrashPageQuery) ([]fm.Entry, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 {
		return nil, 0, fm.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, 0, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	tbl := s.entriesTbl()
	wb := dbport.NewWhereBuilder(d, "e")
	wb.Eq("tenant_id", b.Ref.TenantID).
		Eq("scope_kind", b.Ref.Kind).
		Eq("scope_id", b.Ref.ID).
		IsNotNull("deleted_at").
		IsNotNull("deleted_batch_at")
	countWhere, countArgs, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	rootsFilter := ""
	if q.RootsOnly {
		rootsFilter = fmt.Sprintf(
			" AND (e.parent_id IS NULL OR NOT EXISTS (SELECT 1 FROM %s p WHERE p.tenant_id = e.tenant_id AND p.scope_kind = e.scope_kind AND p.scope_id = e.scope_id AND p.id = e.parent_id AND p.deleted_batch_at = e.deleted_batch_at))",
			tbl,
		)
	}
	total, err := s.queryCount(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s e WHERE %s%s", tbl, countWhere, rootsFilter), countArgs...)
	if err != nil {
		return nil, 0, err
	}
	if q.After != nil {
		wb.KeysetAfter(
			dbport.KeysetBound{Field: "deleted_batch_at", Desc: true, Value: q.After.DeletedBatchAt},
			dbport.KeysetBound{Field: "id", Desc: false, Value: q.After.ID},
		)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf(
		"SELECT e.id, e.tenant_id, e.scope_kind, e.scope_id, e.kind, e.parent_id, e.name, e.normalized_name, e.storage_key, e.content_type, e.size_bytes, e.sha256, e.state, e.deleted_at, e.deleted_batch_at, e.created_by, e.version, e.created_at, e.updated_at FROM %s e WHERE %s%s ORDER BY e.deleted_batch_at DESC, e.id ASC LIMIT %s",
		tbl, whereSQL, rootsFilter, d.Placeholder(len(args)+1),
	)
	args = append(args, q.Limit)
	if q.Offset > 0 {
		query += " OFFSET " + d.Placeholder(len(args)+1)
		args = append(args, q.Offset)
	}
	items, err := s.queryEntries(ctx, query, args...)
	return items, total, err
}

var _ fm.PagedStore = (*Store)(nil)

func (s *Store) FindActiveByName(ctx context.Context, parentID, normalizedName string) (fm.Entry, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return fm.Entry{}, false, scope.ErrDenied
	}
	return s.findActiveByNameForScope(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, parentID, normalizedName)
}

func (s *Store) findActiveByNameForScope(ctx context.Context, tenantID, scopeKind, scopeID, parentID, normalizedName string) (fm.Entry, bool, error) {
	d := s.Dialect.Effective()
	norm := fm.NormalizeName(normalizedName)
	key := fm.ActiveNameKey(parentID, norm)
	var q string
	var args []any
	if parentID == "" {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND (active_name_key = %s OR (parent_id IS NULL AND normalized_name = %s AND deleted_at IS NULL AND state = 'ready')) LIMIT 1",
			s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		args = []any{tenantID, scopeKind, scopeID, key, norm}
	} else {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND (active_name_key = %s OR (parent_id = %s AND normalized_name = %s AND deleted_at IS NULL AND state = 'ready')) LIMIT 1",
			s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		args = []any{tenantID, scopeKind, scopeID, key, parentID, norm}
	}
	list, err := s.queryEntries(ctx, q, args...)
	if err != nil {
		return fm.Entry{}, false, err
	}
	if len(list) == 0 {
		return fm.Entry{}, false, nil
	}
	return list[0], true, nil
}

func (s *Store) ReserveUpload(ctx context.Context, e fm.Entry, res fm.Reservation, quotaLimitBytes int64) error {
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok && (b.Ref.TenantID != e.TenantID || b.Ref.Kind != e.ScopeKind || b.Ref.ID != e.ScopeID) {
		return scope.ErrDenied
	}
	if err := s.verifyParentDir(ctx, e.TenantID, e.ScopeKind, e.ScopeID, e.ParentID); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	nowTS := dbport.TimestampParam(d, e.CreatedAt.UTC())
	insQuota := d.InsertIgnoreSQL(s.quotasTbl(), []string{"tenant_id", "scope_kind", "scope_id", "used_bytes", "reserved_bytes", "updated_at"})
	if _, err := ex.Exec(ctx, insQuota, e.TenantID, e.ScopeKind, e.ScopeID, int64(0), int64(0), nowTS); err != nil {
		return err
	}
	var used, reserved int64
	selQuota := fmt.Sprintf("SELECT used_bytes, reserved_bytes FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s%s",
		s.quotasTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), s.lockSuffix())
	if err := ex.QueryRow(ctx, selQuota, e.TenantID, e.ScopeKind, e.ScopeID).Scan(&used, &reserved); err != nil {
		return err
	}
	if res.ReservedBytes <= 0 || used < 0 || reserved < 0 {
		return fm.ErrInvalid
	}
	if used > math.MaxInt64-reserved {
		return fm.ErrQuotaExceeded
	}
	committed := used + reserved
	if quotaLimitBytes >= 0 {
		if committed > quotaLimitBytes || res.ReservedBytes > quotaLimitBytes-committed {
			return fm.ErrQuotaExceeded
		}
	}
	if res.ReservedBytes > math.MaxInt64-committed {
		return fm.ErrInvalid
	}
	updQuota := fmt.Sprintf("UPDATE %s SET reserved_bytes = reserved_bytes + %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.quotasTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5))
	if _, err := ex.Exec(ctx, updQuota, res.ReservedBytes, nowTS, e.TenantID, e.ScopeKind, e.ScopeID); err != nil {
		return err
	}
	insEntry := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, active_name_key, storage_key, content_type, size_bytes, sha256, state, created_by, version, created_at, updated_at) VALUES (%s)",
		s.entriesTbl(), d.Placeholders(1, 18),
	)
	if _, err := ex.Exec(ctx, insEntry, e.ID, e.TenantID, e.ScopeKind, e.ScopeID, string(fm.KindFile), nullStr(e.ParentID), e.Name, e.NormalizedName, nil, e.StorageKey, e.ContentType, int64(0), "", string(fm.StatePending), e.CreatedBy, e.Version, nowTS, nowTS); err != nil {
		return err
	}
	insRes := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, entry_id, reserved_bytes, principal_id, state, expires_at, created_at) VALUES (%s)",
		s.resTbl(), d.Placeholders(1, 10),
	)
	_, err = ex.Exec(ctx, insRes, res.ID, res.TenantID, res.ScopeKind, res.ScopeID, res.EntryID, res.ReservedBytes, res.PrincipalID, "active", dbport.TimestampParam(d, res.ExpiresAt.UTC()), nowTS)
	return err
}

func (s *Store) FinalizeUpload(ctx context.Context, entryID, resID string, sizeBytes int64, sha, contentType string, policy fm.ConflictPolicy, now time.Time) (fm.Entry, string, error) {
	if sizeBytes < 0 {
		return fm.Entry{}, "", fm.ErrInvalid
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return fm.Entry{}, "", scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return fm.Entry{}, "", err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return fm.Entry{}, "", err
	}
	d := s.Dialect.Effective()
	nowTS := dbport.TimestampParam(d, now.UTC())
	var reservedBytes int64
	selRes := fmt.Sprintf("SELECT reserved_bytes FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = 'active'",
		s.resTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
	if err := ex.QueryRow(ctx, selRes, resID, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID).Scan(&reservedBytes); err != nil {
		return fm.Entry{}, "", fm.ErrConflict
	}
	entry, found, err := s.GetEntry(ctx, entryID)
	if err != nil || !found {
		return fm.Entry{}, "", fm.ErrNotFound
	}
	if err := s.verifyParentDir(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, entry.ParentID); err != nil {
		return fm.Entry{}, "", err
	}
	finalName := entry.Name
	oldKey := ""
	oldSize := int64(0)
	existing, exists, err := s.FindActiveByName(ctx, entry.ParentID, entry.NormalizedName)
	if err != nil {
		return fm.Entry{}, "", err
	}
	if exists {
		switch policy {
		case fm.ConflictOverwrite:
			if existing.Kind != fm.KindFile {
				return fm.Entry{}, "", fm.ErrConflict
			}
			oldKey = existing.StorageKey
			oldSize = existing.SizeBytes
			updOld := fmt.Sprintf("UPDATE %s SET active_name_key = NULL, deleted_at = %s, updated_at = %s WHERE id = %s",
				s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
			if _, err := ex.Exec(ctx, updOld, nowTS, nowTS, existing.ID); err != nil {
				return fm.Entry{}, "", err
			}
		case fm.ConflictAutoRename:
			ext := filepath.Ext(entry.Name)
			base := strings.TrimSuffix(entry.Name, ext)
			for i := 1; i < 1000; i++ {
				cand := fmt.Sprintf("%s (%d)%s", base, i, ext)
				_, taken, cErr := s.FindActiveByName(ctx, entry.ParentID, fm.NormalizeName(cand))
				if cErr != nil {
					return fm.Entry{}, "", cErr
				}
				if !taken {
					finalName = cand
					break
				}
			}
		default:
			return fm.Entry{}, "", fm.ErrConflict
		}
	}
	normName := fm.NormalizeName(finalName)
	activeKey := fm.ActiveNameKey(entry.ParentID, finalName)
	updEntry := fmt.Sprintf(
		"UPDATE %s SET name = %s, normalized_name = %s, active_name_key = %s, size_bytes = %s, sha256 = %s, content_type = %s, state = 'ready', updated_at = %s WHERE id = %s AND state = 'pending'",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	if _, err := ex.Exec(ctx, updEntry, finalName, normName, activeKey, sizeBytes, sha, contentType, nowTS, entryID); err != nil {
		if dbport.IsUniqueViolation(err) {
			return fm.Entry{}, "", fm.ErrConflict
		}
		return fm.Entry{}, "", err
	}
	updRes := fmt.Sprintf("UPDATE %s SET state = 'consumed' WHERE id = %s", s.resTbl(), d.Placeholder(1))
	if _, err := ex.Exec(ctx, updRes, resID); err != nil {
		return fm.Entry{}, "", err
	}
	updQuota := fmt.Sprintf(
		"UPDATE %s SET reserved_bytes = CASE WHEN reserved_bytes > %s THEN reserved_bytes - %s ELSE 0 END, used_bytes = CASE WHEN used_bytes + %s > %s THEN used_bytes + %s - %s ELSE 0 END, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.quotasTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
	)
	if _, err := ex.Exec(ctx, updQuota, reservedBytes, reservedBytes, sizeBytes, oldSize, sizeBytes, oldSize, nowTS, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
		return fm.Entry{}, "", err
	}
	entry.Name = finalName
	entry.NormalizedName = normName
	entry.SizeBytes = sizeBytes
	entry.SHA256 = sha
	entry.ContentType = contentType
	entry.State = fm.StateReady
	entry.UpdatedAt = now.UTC()
	return entry, oldKey, nil
}

func (s *Store) FailUpload(ctx context.Context, entryID, resID string, now time.Time) error {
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
	nowTS := dbport.TimestampParam(d, now.UTC())
	var reservedBytes int64
	selRes := fmt.Sprintf("SELECT reserved_bytes FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = 'active'",
		s.resTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
	if err := ex.QueryRow(ctx, selRes, resID, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID).Scan(&reservedBytes); err != nil {
		return nil
	}
	_, _ = ex.Exec(ctx, fmt.Sprintf("UPDATE %s SET state = 'released' WHERE id = %s", s.resTbl(), d.Placeholder(1)), resID)
	_, _ = ex.Exec(ctx, fmt.Sprintf("UPDATE %s SET state = 'failed', active_name_key = NULL, updated_at = %s WHERE id = %s", s.entriesTbl(), d.Placeholder(1), d.Placeholder(2)), nowTS, entryID)
	updQuota := fmt.Sprintf("UPDATE %s SET reserved_bytes = CASE WHEN reserved_bytes > %s THEN reserved_bytes - %s ELSE 0 END, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.quotasTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6))
	_, err = ex.Exec(ctx, updQuota, reservedBytes, reservedBytes, nowTS, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID)
	return err
}

func (s *Store) MoveEntry(ctx context.Context, id, newParentID, newName string, now time.Time) (fm.Entry, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return fm.Entry{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return fm.Entry{}, err
	}
	entry, found, err := s.GetEntry(ctx, id)
	if err != nil || !found || entry.DeletedAt != nil || entry.State != fm.StateReady {
		return fm.Entry{}, fm.ErrNotFound
	}
	// Prevent moving a directory into itself or any of its descendants.
	cur := newParentID
	for cur != "" {
		if cur == id {
			return fm.Entry{}, fm.ErrConflict
		}
		p, pFound, pErr := s.GetEntry(ctx, cur)
		if pErr != nil || !pFound || p.Kind != fm.KindDirectory || p.DeletedAt != nil || p.State != fm.StateReady {
			return fm.Entry{}, fm.ErrNotFound
		}
		cur = p.ParentID
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return fm.Entry{}, err
	}
	d := s.Dialect.Effective()
	norm := fm.NormalizeName(newName)
	if existing, exists, err := s.findActiveByNameForScope(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, newParentID, norm); err != nil {
		return fm.Entry{}, err
	} else if exists && existing.ID != id {
		return fm.Entry{}, fm.ErrConflict
	}
	q := fmt.Sprintf(
		"UPDATE %s SET parent_id = %s, name = %s, normalized_name = %s, active_name_key = %s, version = version + 1, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
	)
	_, err = ex.Exec(ctx, q, nullStr(newParentID), newName, norm, fm.ActiveNameKey(newParentID, newName), dbport.TimestampParam(d, now.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	if dbport.IsUniqueViolation(err) {
		return fm.Entry{}, fm.ErrConflict
	}
	if err != nil {
		return fm.Entry{}, err
	}
	entry.ParentID = newParentID
	entry.Name = newName
	entry.NormalizedName = norm
	entry.Version++
	entry.UpdatedAt = now.UTC()
	return entry, nil
}

func (s *Store) SoftDeleteSubtree(ctx context.Context, rootID string, batchAt time.Time) (int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	root, found, err := s.GetEntry(ctx, rootID)
	if err != nil || !found || root.DeletedAt != nil || root.State != fm.StateReady {
		return 0, fm.ErrNotFound
	}
	ids := []string{rootID}
	queue := []string{rootID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		children, err := s.ListChildren(ctx, cur)
		if err != nil {
			return 0, err
		}
		for _, ch := range children {
			ids = append(ids, ch.ID)
			if ch.Kind == fm.KindDirectory {
				queue = append(queue, ch.ID)
			}
		}
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, batchAt.UTC())
	var total int64
	upd := fmt.Sprintf("UPDATE %s SET active_name_key = NULL, deleted_at = %s, deleted_batch_at = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND deleted_at IS NULL",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7))
	for _, id := range ids {
		res, err := ex.Exec(ctx, upd, ts, ts, ts, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
		if err != nil {
			return 0, err
		}
		total += res.RowsAffected
	}
	return total, nil
}

func (s *Store) ListTrash(ctx context.Context, rootsOnly bool) ([]fm.Entry, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND deleted_at IS NOT NULL AND deleted_batch_at IS NOT NULL ORDER BY deleted_batch_at DESC, id ASC",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	all, err := s.queryEntries(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID)
	if err != nil || !rootsOnly {
		return all, err
	}
	batchByID := make(map[string]time.Time, len(all))
	for _, e := range all {
		if e.DeletedBatchAt != nil {
			batchByID[e.ID] = *e.DeletedBatchAt
		}
	}
	var roots []fm.Entry
	for _, e := range all {
		if e.ParentID != "" && e.DeletedBatchAt != nil {
			if pb, ok := batchByID[e.ParentID]; ok && pb.Equal(*e.DeletedBatchAt) {
				continue
			}
		}
		roots = append(roots, e)
	}
	return roots, nil
}

func (s *Store) RestoreBatch(ctx context.Context, batchAt, now time.Time) (int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	batchTS := dbport.TimestampParam(d, batchAt.UTC())
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND deleted_batch_at = %s ORDER BY parent_id ASC, id ASC",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	items, err := s.queryEntries(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, batchTS)
	if err != nil {
		return 0, err
	}
	inBatch := make(map[string]bool, len(items))
	for _, e := range items {
		inBatch[e.ID] = true
	}
	for _, e := range items {
		if e.ParentID != "" && !inBatch[e.ParentID] {
			if err := s.verifyParentDir(ctx, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, e.ParentID); err != nil {
				return 0, err
			}
		}
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	nowTS := dbport.TimestampParam(d, now.UTC())
	var restored int64
	for _, e := range items {
		name := e.Name
		if _, taken, err := s.FindActiveByName(ctx, e.ParentID, fm.NormalizeName(name)); err != nil {
			return 0, err
		} else if taken {
			ext := filepath.Ext(name)
			base := strings.TrimSuffix(name, ext)
			for i := 1; i < 1000; i++ {
				cand := fmt.Sprintf("%s (restored %d)%s", base, i, ext)
				if _, still, _ := s.FindActiveByName(ctx, e.ParentID, fm.NormalizeName(cand)); !still {
					name = cand
					break
				}
			}
		}
		upd := fmt.Sprintf(
			"UPDATE %s SET name = %s, normalized_name = %s, active_name_key = %s, deleted_at = NULL, deleted_batch_at = NULL, updated_at = %s WHERE id = %s",
			s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		res, err := ex.Exec(ctx, upd, name, fm.NormalizeName(name), fm.ActiveNameKey(e.ParentID, name), nowTS, e.ID)
		if err != nil {
			return 0, err
		}
		restored += res.RowsAffected
	}
	return restored, nil
}

// ReclaimExpiredReservations releases active reservations past expires_at,
// marks still-pending entries failed, and subtracts reserved bytes from quotas.
func (s *Store) ReclaimExpiredReservations(ctx context.Context, now time.Time) (int64, error) {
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
	nowTS := dbport.TimestampParam(d, now.UTC())
	sel := fmt.Sprintf(
		"SELECT id, entry_id, reserved_bytes FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = 'active' AND expires_at <= %s",
		s.resTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := ex.Query(ctx, sel, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, nowTS)
	if err != nil {
		return 0, err
	}
	type expiredRes struct {
		id, entryID string
		bytes       int64
	}
	var list []expiredRes
	for rows.Next() {
		var er expiredRes
		if err := rows.Scan(&er.id, &er.entryID, &er.bytes); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, er)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(list) == 0 {
		return 0, err
	}
	var totalBytes int64
	updRes := fmt.Sprintf("UPDATE %s SET state = 'released' WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND state = 'active'", s.resTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
	updEntry := fmt.Sprintf("UPDATE %s SET state = 'failed', active_name_key = NULL, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND state = 'pending'", s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5))
	for _, er := range list {
		if _, err := ex.Exec(ctx, updRes, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, er.id); err != nil {
			return 0, err
		}
		if _, err := ex.Exec(ctx, updEntry, nowTS, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, er.entryID); err != nil {
			return 0, err
		}
		totalBytes += er.bytes
	}
	if totalBytes > 0 {
		updQuota := fmt.Sprintf(
			"UPDATE %s SET reserved_bytes = CASE WHEN reserved_bytes > %s THEN reserved_bytes - %s ELSE 0 END, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			s.quotasTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		if _, err := ex.Exec(ctx, updQuota, totalBytes, totalBytes, nowTS, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
			return 0, err
		}
	}
	return int64(len(list)), nil
}

// PurgeExpiredTrash permanently deletes trashed entries older than cutoff
// (children before parents), decrements quotas.used_bytes, and returns
// deleted file storage keys for out-of-transaction physical blob removal.
func (s *Store) PurgeExpiredTrash(ctx context.Context, cutoff time.Time) ([]string, int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	cutTS := dbport.TimestampParam(d, cutoff.UTC())
	sel := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, storage_key, content_type, size_bytes, sha256, state, deleted_at, deleted_batch_at, created_by, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND deleted_at IS NOT NULL AND deleted_at <= %s",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	items, err := s.queryEntries(ctx, sel, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, cutTS)
	if err != nil || len(items) == 0 {
		return nil, 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return nil, 0, err
	}
	remaining := make(map[string]fm.Entry, len(items))
	var storageKeys []string
	var reclaimedBytes int64
	for _, e := range items {
		remaining[e.ID] = e
		if e.Kind == fm.KindFile && e.State == fm.StateReady {
			if e.StorageKey != "" {
				storageKeys = append(storageKeys, e.StorageKey)
			}
			// Overwritten rows have DeletedBatchAt == nil because FinalizeUpload
			// already deducted their size from quotas.used_bytes.
			if e.DeletedBatchAt != nil {
				reclaimedBytes += e.SizeBytes
			}
		}
	}
	delFailedSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND parent_id = %s AND state = 'failed'",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	delSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.entriesTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var purged int64
	for len(remaining) > 0 {
		hasChild := make(map[string]bool, len(remaining))
		for _, e := range remaining {
			if e.ParentID != "" {
				if _, ok := remaining[e.ParentID]; ok {
					hasChild[e.ParentID] = true
				}
			}
		}
		var batch []string
		for id := range remaining {
			if !hasChild[id] {
				batch = append(batch, id)
			}
		}
		if len(batch) == 0 {
			return nil, 0, fm.ErrConflict
		}
		for _, id := range batch {
			if remaining[id].Kind == fm.KindDirectory {
				if _, err := ex.Exec(ctx, delFailedSQL, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id); err != nil {
					return nil, 0, err
				}
			}
			res, err := ex.Exec(ctx, delSQL, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
			if err != nil {
				return nil, 0, err
			}
			purged += res.RowsAffected
			delete(remaining, id)
		}
	}
	if reclaimedBytes > 0 {
		nowTS := dbport.TimestampParam(d, cutoff.UTC())
		updQuota := fmt.Sprintf(
			"UPDATE %s SET used_bytes = CASE WHEN used_bytes > %s THEN used_bytes - %s ELSE 0 END, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			s.quotasTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		if _, err := ex.Exec(ctx, updQuota, reclaimedBytes, reclaimedBytes, nowTS, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
			return nil, 0, err
		}
	}
	return storageKeys, purged, nil
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func (s *Store) queryEntries(ctx context.Context, q string, args ...any) ([]fm.Entry, error) {
	var rows dbport.Rows
	var err error
	if ex, eErr := dbport.Current(ctx); eErr == nil {
		rows, err = ex.Query(ctx, q, args...)
	} else if errors.Is(eErr, uow.ErrRequired) {
		var r *sql.Rows
		r, err = s.DB.QueryContext(ctx, q, args...)
		if err == nil {
			rows = stdRows{r}
		}
	} else {
		return nil, eErr
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fm.Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func scanEntry(r interface{ Scan(...any) error }) (fm.Entry, error) {
	var e fm.Entry
	var kindStr, stateStr string
	var parent sql.NullString
	var rawDel, rawBatch, rawC, rawU any
	if err := r.Scan(
		&e.ID, &e.TenantID, &e.ScopeKind, &e.ScopeID, &kindStr, &parent,
		&e.Name, &e.NormalizedName, &e.StorageKey, &e.ContentType, &e.SizeBytes, &e.SHA256, &stateStr,
		&rawDel, &rawBatch, &e.CreatedBy, &e.Version, &rawC, &rawU,
	); err != nil {
		return fm.Entry{}, err
	}
	e.Kind = fm.EntryKind(kindStr)
	e.State = fm.EntryState(stateStr)
	e.ParentID = parent.String
	if rawDel != nil {
		if t, err := dbport.ParseTimestamp(rawDel); err == nil {
			e.DeletedAt = &t
		}
	}
	if rawBatch != nil {
		if t, err := dbport.ParseTimestamp(rawBatch); err == nil {
			e.DeletedBatchAt = &t
		}
	}
	if t, err := dbport.ParseTimestamp(rawC); err == nil {
		e.CreatedAt = t
	}
	if t, err := dbport.ParseTimestamp(rawU); err == nil {
		e.UpdatedAt = t
	}
	return e, nil
}
