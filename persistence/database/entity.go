package database

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
)

// EntityConfig configures an immutable EntityMeta[T] once per repository.
// Soft-delete and optimistic-version columns are auto-enabled when T satisfies
// domain.SoftDeleteEntity or domain.VersionedEntity.
type EntityConfig struct {
	Table            string
	Alias            string
	OwnerMode        OwnerMode
	SoftDeleteColumn string // defaults to "deleted_at" when T implements domain.SoftDeleteEntity
	DeletedByColumn  string // defaults to "deleted_by" when T implements domain.SoftDeleteEntity
	VersionColumn    string // defaults to "version" when T implements domain.VersionedEntity
	AllowedSorts     map[string]string
	MaxLimit         int
	MaxOffset        int
	Filters          []FilterPredicate
}

// EntityMeta[T] binds one table definition to a concrete Go domain entity type
// T. It inspects T's capability interfaces exactly once at construction (zero
// per-row reflection) and automatically enforces trusted Owner isolation,
// typed SoftDeleteEntity datafilters, and VersionedEntity optimistic locks
// across PostgreSQL, MySQL, and SQLite.
type EntityMeta[T any] struct {
	table         string
	alias         string
	ownerMode     OwnerMode
	softDelete    bool
	softDeleteCol string
	deletedByCol  string
	versioned     bool
	versionCol    string
	lockable      bool
	allowedSorts  map[string]string
	maxLimit      int
	maxOffset     int
	filters       []FilterPredicate
}

var (
	softDeleteIface = reflect.TypeFor[domain.SoftDeleteEntity]()
	versionedIface  = reflect.TypeFor[domain.VersionedEntity]()
	lockableIface   = reflect.TypeFor[domain.LockableEntity]()
)

func typeImplements(t, iface reflect.Type) bool {
	if t == nil {
		return false
	}
	if t.Implements(iface) {
		return true
	}
	if t.Kind() != reflect.Ptr && reflect.PointerTo(t).Implements(iface) {
		return true
	}
	return false
}

// NewEntityMeta constructs an immutable EntityMeta[T], automatically detecting
// domain.SoftDeleteEntity and domain.VersionedEntity capabilities on T.
func NewEntityMeta[T any](cfg EntityConfig) (*EntityMeta[T], error) {
	table := strings.TrimSpace(cfg.Table)
	if table == "" {
		return nil, fmt.Errorf("%w: EntityMeta requires a non-empty Table name", ErrInvalidQuerySpec)
	}
	t := reflect.TypeFor[T]()
	isSoftDelete := typeImplements(t, softDeleteIface)
	isVersioned := typeImplements(t, versionedIface)
	isLockable := typeImplements(t, lockableIface)

	softCol := strings.TrimSpace(cfg.SoftDeleteColumn)
	deletedByCol := strings.TrimSpace(cfg.DeletedByColumn)
	if isSoftDelete {
		if softCol == "" {
			softCol = "deleted_at"
		}
		if deletedByCol == "" {
			deletedByCol = "deleted_by"
		}
	}
	verCol := strings.TrimSpace(cfg.VersionColumn)
	if isVersioned && verCol == "" {
		verCol = "version"
	}

	sorts := make(map[string]string, len(cfg.AllowedSorts))
	for k, v := range cfg.AllowedSorts {
		sorts[k] = v
	}
	filters := make([]FilterPredicate, len(cfg.Filters))
	copy(filters, cfg.Filters)

	return &EntityMeta[T]{
		table:         table,
		alias:         strings.TrimSpace(cfg.Alias),
		ownerMode:     cfg.OwnerMode,
		softDelete:    isSoftDelete,
		softDeleteCol: softCol,
		deletedByCol:  deletedByCol,
		versioned:     isVersioned,
		versionCol:    verCol,
		lockable:      isLockable,
		allowedSorts:  sorts,
		maxLimit:      cfg.MaxLimit,
		maxOffset:     cfg.MaxOffset,
		filters:       filters,
	}, nil
}

// MustEntityMeta panics on invalid static configuration; intended for package-level vars.
func MustEntityMeta[T any](cfg EntityConfig) *EntityMeta[T] {
	m, err := NewEntityMeta[T](cfg)
	if err != nil {
		panic(err)
	}
	return m
}

func (m *EntityMeta[T]) IsSoftDeletable() bool { return m.softDelete }
func (m *EntityMeta[T]) IsVersioned() bool     { return m.versioned }
func (m *EntityMeta[T]) IsLockable() bool      { return m.lockable }
func (m *EntityMeta[T]) Table() string         { return m.table }

func (m *EntityMeta[T]) baseSpec() QuerySpec {
	return QuerySpec{
		Table:            m.table,
		Alias:            m.alias,
		OwnerMode:        m.ownerMode,
		SoftDeleteColumn: m.softDeleteCol,
		Filters:          m.filters,
		AllowedSorts:     m.allowedSorts,
		MaxLimit:         m.maxLimit,
		MaxOffset:        m.maxOffset,
	}
}

// EntitySelect[T] is a fluent, dialect-neutral SELECT builder derived from EntityMeta[T].
type EntitySelect[T any] struct {
	spec QuerySpec
}

// Select starts a dialect-neutral SELECT query with automatic Owner and DataFilter binding.
func (m *EntityMeta[T]) Select(columns ...string) *EntitySelect[T] {
	spec := m.baseSpec()
	spec.Columns = append([]string(nil), columns...)
	return &EntitySelect[T]{spec: spec}
}

// Where adds business filter predicates.
func (s *EntitySelect[T]) Where(fn func(*WhereBuilder)) *EntitySelect[T] {
	prev := s.spec.Where
	s.spec.Where = func(w *WhereBuilder) {
		if prev != nil {
			prev(w)
		}
		if fn != nil {
			fn(w)
		}
	}
	return s
}

// OrderBy appends an allowlisted sort key.
func (s *EntitySelect[T]) OrderBy(field string, desc bool) *EntitySelect[T] {
	s.spec.Sorts = append(s.spec.Sorts, SortField{Field: field, Desc: desc})
	return s
}

// Page sets bounded LIMIT and OFFSET.
func (s *EntitySelect[T]) Page(limit, offset int) *EntitySelect[T] {
	s.spec.Limit = limit
	s.spec.Offset = offset
	return s
}

// After sets lexicographic keyset continuation bounds matching the leading
// OrderBy prefix. Mutually exclusive with a non-zero Offset.
func (s *EntitySelect[T]) After(bounds ...KeysetBound) *EntitySelect[T] {
	if len(bounds) == 0 {
		s.spec.KeysetAfter = nil
		return s
	}
	s.spec.KeysetAfter = append([]KeysetBound(nil), bounds...)
	return s
}

// Build renders the portable SELECT SQL and arguments for dialect d.
func (s *EntitySelect[T]) Build(ctx context.Context, d Dialect) (string, []any, error) {
	return s.spec.BuildSelect(ctx, d)
}

// WithLock sets the row-locking strategy; see RowLock for engine semantics.
func (s *EntitySelect[T]) WithLock(lock RowLock) *EntitySelect[T] {
	s.spec.Lock = lock
	return s
}

// ForUpdate locks the selected rows exclusively (FOR UPDATE).
func (s *EntitySelect[T]) ForUpdate() *EntitySelect[T] { return s.WithLock(RowLockUpdate) }

// ForShare locks the selected rows in shared mode (FOR SHARE).
func (s *EntitySelect[T]) ForShare() *EntitySelect[T] { return s.WithLock(RowLockShare) }

// ForUpdateNoWait fails immediately instead of waiting for a row lock.
func (s *EntitySelect[T]) ForUpdateNoWait() *EntitySelect[T] { return s.WithLock(RowLockUpdateNoWait) }

// ForShareNoWait fails immediately instead of waiting for a shared row lock.
func (s *EntitySelect[T]) ForShareNoWait() *EntitySelect[T] { return s.WithLock(RowLockShareNoWait) }

// ForUpdateSkipLocked skips rows already locked by another transaction.
func (s *EntitySelect[T]) ForUpdateSkipLocked() *EntitySelect[T] {
	return s.WithLock(RowLockUpdateSkipLocked)
}

// ForShareSkipLocked skips rows already locked by another transaction.
func (s *EntitySelect[T]) ForShareSkipLocked() *EntitySelect[T] {
	return s.WithLock(RowLockShareSkipLocked)
}

// Query builds and runs the SELECT on the current unit of work; a locked
// select runs through QueryWrite and therefore requires a ReadWrite UOW.
func (s *EntitySelect[T]) Query(ctx context.Context, d Dialect) (Rows, error) {
	return s.spec.Query(ctx, d)
}

// QueryRow builds and runs the SELECT as a single-row statement; a locked
// select runs through QueryRowWrite and therefore requires a ReadWrite UOW.
func (s *EntitySelect[T]) QueryRow(ctx context.Context, d Dialect) Row {
	return s.spec.QueryRow(ctx, d)
}

// BuildCount renders SELECT COUNT(*) with automatic Owner and DataFilter predicates.
func (m *EntityMeta[T]) BuildCount(ctx context.Context, d Dialect, whereFn func(*WhereBuilder)) (string, []any, error) {
	spec := m.baseSpec()
	spec.Where = whereFn
	return spec.BuildCount(ctx, d)
}

// BuildInsert renders a dialect-neutral INSERT statement that automatically
// prepends trusted Owner columns (tenant_id, scope_kind, scope_id or tenant_id)
// from CurrentOwner(ctx).
func (m *EntityMeta[T]) BuildInsert(ctx context.Context, d Dialect, values []ColumnValue) (string, []any, error) {
	return m.buildInsert(ctx, d, values, false)
}

// BuildInsertIgnore renders a dialect-neutral idempotent INSERT statement:
//   - PostgreSQL: INSERT INTO ... VALUES (...) ON CONFLICT DO NOTHING
//   - MySQL:      INSERT IGNORE INTO ... VALUES (...)
//   - SQLite:     INSERT OR IGNORE INTO ... VALUES (...)
//
// Trusted Owner columns are automatically prepended from CurrentOwner(ctx).
func (m *EntityMeta[T]) BuildInsertIgnore(ctx context.Context, d Dialect, values []ColumnValue) (string, []any, error) {
	return m.buildInsert(ctx, d, values, true)
}

func (m *EntityMeta[T]) buildInsert(ctx context.Context, d Dialect, values []ColumnValue, ignoreConflict bool) (string, []any, error) {
	if d.Placeholder == nil || d.Identifier == nil {
		return "", nil, fmt.Errorf("%w: invalid dialect", ErrInvalidQuerySpec)
	}
	owner, err := CurrentOwner(ctx)
	if err != nil {
		return "", nil, err
	}
	if len(values) == 0 {
		return "", nil, fmt.Errorf("%w: insert requires at least one column value", ErrInvalidQuerySpec)
	}

	var all []ColumnValue
	switch m.ownerMode {
	case OwnerModeScopeAware:
		all = append(all,
			ColumnValue{Column: "tenant_id", Value: owner.TenantID},
			ColumnValue{Column: "scope_kind", Value: owner.ScopeKind},
			ColumnValue{Column: "scope_id", Value: owner.ScopeID},
		)
	case OwnerModeTenantOnly:
		all = append(all, ColumnValue{Column: "tenant_id", Value: owner.TenantID})
	default:
		return "", nil, fmt.Errorf("%w: unknown OwnerMode %d", ErrInvalidQuerySpec, m.ownerMode)
	}
	for _, cv := range values {
		col := strings.TrimSpace(cv.Column)
		if col == "" {
			return "", nil, fmt.Errorf("%w: empty insert column", ErrInvalidQuerySpec)
		}
		if isProtectedOwnerColumn(col, m.ownerMode) {
			return "", nil, fmt.Errorf("%w: cannot specify owner column %q in insert values", ErrInvalidQuerySpec, col)
		}
	}
	all = append(all, values...)

	cols := make([]string, len(all))
	phs := make([]string, len(all))
	args := make([]any, len(all))
	for i, cv := range all {
		col := strings.TrimSpace(cv.Column)
		if col == "" {
			return "", nil, fmt.Errorf("%w: empty insert column", ErrInvalidQuerySpec)
		}
		cols[i] = d.Identifier(col)
		phs[i] = d.Placeholder(i + 1)
		args[i] = cv.Value
	}

	var b strings.Builder
	if ignoreConflict {
		switch d.Engine {
		case EngineMySQL:
			b.WriteString("INSERT IGNORE INTO ")
		case EngineSQLite:
			b.WriteString("INSERT OR IGNORE INTO ")
		case EnginePostgres, "":
			b.WriteString("INSERT INTO ")
		default:
			return "", nil, fmt.Errorf("%w: %q", ErrUnsupportedEngine, d.Engine)
		}
	} else {
		b.WriteString("INSERT INTO ")
	}
	b.WriteString(d.Identifier(m.table))
	b.WriteString(" (")
	b.WriteString(strings.Join(cols, ", "))
	b.WriteString(") VALUES (")
	b.WriteString(strings.Join(phs, ", "))
	b.WriteString(")")
	if ignoreConflict && (d.Engine == EnginePostgres || d.Engine == "") {
		b.WriteString(" ON CONFLICT DO NOTHING")
	}
	return b.String(), args, nil
}

// BuildOptimisticUpdate renders a dialect-neutral UPDATE with automatic Owner,
// SoftDelete filter, expectedVersion >= 1 check, and atomic version increment.
func (m *EntityMeta[T]) BuildOptimisticUpdate(
	ctx context.Context,
	d Dialect,
	sets []ColumnValue,
	expectedVersion int64,
	whereFn func(*WhereBuilder),
) (string, []any, error) {
	spec := m.baseSpec()
	spec.Where = whereFn
	vCol := m.versionCol
	if vCol == "" {
		vCol = "version"
	}
	return spec.BuildOptimisticUpdate(ctx, d, sets, vCol, expectedVersion)
}

// BuildSoftDelete renders a dialect-neutral logical delete UPDATE for entities
// implementing domain.SoftDeleteEntity.
func (m *EntityMeta[T]) BuildSoftDelete(
	ctx context.Context,
	d Dialect,
	deletedAt time.Time,
	deletedBy string,
	expectedVersion int64,
	whereFn func(*WhereBuilder),
) (string, []any, error) {
	if !m.softDelete {
		return "", nil, fmt.Errorf("%w: entity for table %q does not implement domain.SoftDeleteEntity", ErrInvalidQuerySpec, m.table)
	}
	if deletedAt.IsZero() {
		return "", nil, fmt.Errorf("%w: deletedAt must be non-zero", domain.ErrInvalidTimestamp)
	}
	sets := []ColumnValue{
		{Column: m.softDeleteCol, Value: TimestampParam(d, deletedAt)},
		{Column: m.deletedByCol, Value: deletedBy},
	}
	return m.BuildOptimisticUpdate(ctx, d, sets, expectedVersion, whereFn)
}

// BuildLockAwareUpdate wraps BuildOptimisticUpdate for entities embedding
// domain.Lockable, atomically checking checkout-lock ownership (or expiry) in
// the same SQL WHERE clause and clearing expired stale lock columns on write.
func (m *EntityMeta[T]) BuildLockAwareUpdate(
	ctx context.Context,
	d Dialect,
	sets []ColumnValue,
	expectedVersion int64,
	presentedTokenHash string,
	now time.Time,
	bypass bool,
	whereFn func(*WhereBuilder),
) (string, []any, error) {
	if !m.lockable {
		return "", nil, fmt.Errorf("%w: entity for table %q does not implement domain.LockableEntity", ErrInvalidQuerySpec, m.table)
	}
	if bypass {
		return m.BuildOptimisticUpdate(ctx, d, sets, expectedVersion, whereFn)
	}
	if now.IsZero() {
		return "", nil, fmt.Errorf("%w: now must be non-zero", domain.ErrInvalidTimestamp)
	}
	ts := TimestampParam(d, now.UTC())
	mergedSets := append([]ColumnValue(nil), sets...)
	if presentedTokenHash == "" {
		mergedSets = append(mergedSets,
			ColumnValue{Column: "lock_token_hash", Value: ""},
			ColumnValue{Column: "lock_holder_id", Value: ""},
			ColumnValue{Column: "lock_expires_at", Value: nil},
		)
	}
	sqlText, args, err := m.BuildOptimisticUpdate(ctx, d, mergedSets, expectedVersion, whereFn)
	if err != nil {
		return "", nil, err
	}
	de := d.Effective()
	p1 := de.Placeholder(len(args) + 1)
	p2 := de.Placeholder(len(args) + 2)
	clause := fmt.Sprintf(" AND (lock_token_hash IS NULL OR lock_token_hash = '' OR lock_expires_at <= %s OR lock_token_hash = %s)", p1, p2)
	return sqlText + clause, append(args, ts, presentedTokenHash), nil
}
