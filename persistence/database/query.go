package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
)

// OwnerMode selects whether a table is isolated by full ScopeRef
// (tenant_id, scope_kind, scope_id) or tenant_id only.
type OwnerMode int

const (
	// OwnerModeScopeAware enforces exact (tenant_id, scope_kind, scope_id)
	// predicates from database.CurrentOwner(ctx). This is the zero-value default.
	OwnerModeScopeAware OwnerMode = iota
	// OwnerModeTenantOnly enforces tenant_id from database.CurrentOwner(ctx).
	OwnerModeTenantOnly
)

const (
	DefaultMaxLimit  = 100
	DefaultMaxOffset = 10000
)

// KeysetBound represents one column comparison term in a lexicographic keyset
// continuation predicate. Field holds a SQL column name when passed directly to
// WhereBuilder.KeysetAfter, or a logical sort key mapped through AllowedSorts
// when used in QuerySpec.KeysetAfter / EntitySelect.After.
type KeysetBound struct {
	Field string
	Desc  bool
	Value any
}

var (
	// ErrInvalidQuerySpec reports a missing table/column, invalid pagination, or
	// malformed query specification.
	ErrInvalidQuerySpec = errors.New("DATABASE_INVALID_QUERY_SPEC")
	// ErrDisallowedSort reports a sort key not present in AllowedSorts.
	ErrDisallowedSort = errors.New("DATABASE_DISALLOWED_SORT")
)

// SortField requests ordering by a logical field mapped through AllowedSorts.
type SortField struct {
	Field string
	Desc  bool
}

// ColumnValue represents one column assignment in an INSERT or UPDATE statement.
type ColumnValue struct {
	Column string
	Value  any
}

// FilterPredicate attaches a context-checked business filter condition to a
// WhereBuilder or QuerySpec. Construct with TypedFilter[F](column, op, value).
type FilterPredicate struct {
	IsEnabled func(context.Context) bool
	Column    string
	Op        string // e.g. "=", "IS NULL", "IS NOT NULL"
	Value     any    // ignored when Op is "IS NULL" or "IS NOT NULL"
}

// TypedFilter binds a type-safe datafilter F to a SQL column predicate.
func TypedFilter[F any](column, op string, value any) FilterPredicate {
	return FilterPredicate{
		IsEnabled: func(ctx context.Context) bool { return datafilter.IsEnabled[F](ctx) },
		Column:    column,
		Op:        op,
		Value:     value,
	}
}

// WhereBuilder builds dialect-neutral, parameterized WHERE predicates that
// automatically bind trusted Owner, active typed datafilters, and optional
// optimistic-concurrency version checks.
type WhereBuilder struct {
	dialect Dialect
	alias   string
	clauses []string
	args    []any
	err     error
}

// NewWhereBuilder creates a WhereBuilder using d and optional table alias.
func NewWhereBuilder(d Dialect, alias string) *WhereBuilder {
	if d.Placeholder == nil || d.Identifier == nil {
		return &WhereBuilder{err: fmt.Errorf("%w: dialect requires Placeholder and Identifier functions", ErrInvalidQuerySpec)}
	}
	return &WhereBuilder{
		dialect: d,
		alias:   strings.TrimSpace(alias),
	}
}

func (w *WhereBuilder) col(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty column name", ErrInvalidQuerySpec)
	}
	if w.alias != "" {
		return w.dialect.Identifier(w.alias) + "." + w.dialect.Identifier(trimmed), nil
	}
	return w.dialect.Identifier(trimmed), nil
}

func (w *WhereBuilder) nextPlaceholder() string {
	return w.dialect.Placeholder(len(w.args) + 1)
}

// ApplyOwner binds the trusted Owner from ctx. Fails closed when ctx lacks a
// valid scope binding.
func (w *WhereBuilder) ApplyOwner(ctx context.Context, mode OwnerMode) *WhereBuilder {
	if w.err != nil {
		return w
	}
	owner, err := CurrentOwner(ctx)
	if err != nil {
		w.err = err
		return w
	}
	switch mode {
	case OwnerModeScopeAware:
		w.Eq("tenant_id", owner.TenantID)
		w.Eq("scope_kind", owner.ScopeKind)
		w.Eq("scope_id", owner.ScopeID)
	case OwnerModeTenantOnly:
		w.Eq("tenant_id", owner.TenantID)
	default:
		w.err = fmt.Errorf("%w: unknown OwnerMode %d", ErrInvalidQuerySpec, mode)
	}
	return w
}

// ApplySoftDelete appends "<col> IS NULL" when datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)
// is active and softDeleteCol is non-empty.
func (w *WhereBuilder) ApplySoftDelete(ctx context.Context, softDeleteCol string) *WhereBuilder {
	if w.err != nil || strings.TrimSpace(softDeleteCol) == "" {
		return w
	}
	if datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
		w.IsNull(softDeleteCol)
	}
	return w
}

// ApplyFilterPredicate appends f when f.IsEnabled(ctx) is true.
func (w *WhereBuilder) ApplyFilterPredicate(ctx context.Context, f FilterPredicate) *WhereBuilder {
	if w.err != nil {
		return w
	}
	if f.IsEnabled != nil && !f.IsEnabled(ctx) {
		return w
	}
	op := strings.ToUpper(strings.TrimSpace(f.Op))
	switch op {
	case "IS NULL":
		return w.IsNull(f.Column)
	case "IS NOT NULL":
		return w.IsNotNull(f.Column)
	case "=", "!=", "<>", ">", ">=", "<", "<=":
		return w.compare(f.Column, op, f.Value)
	default:
		w.err = fmt.Errorf("%w: unsupported filter operator %q", ErrInvalidQuerySpec, f.Op)
		return w
	}
}

// ExpectedVersion adds an optimistic-concurrency predicate and rejects
// expected <= 0 via domain.ValidateExpectedVersion.
func (w *WhereBuilder) ExpectedVersion(versionCol string, expected int64) *WhereBuilder {
	if w.err != nil {
		return w
	}
	if err := domain.ValidateExpectedVersion(expected); err != nil {
		w.err = err
		return w
	}
	return w.Eq(versionCol, expected)
}

func (w *WhereBuilder) compare(column, op string, value any) *WhereBuilder {
	if w.err != nil {
		return w
	}
	colSQL, err := w.col(column)
	if err != nil {
		w.err = err
		return w
	}
	ph := w.nextPlaceholder()
	w.clauses = append(w.clauses, colSQL+" "+op+" "+ph)
	w.args = append(w.args, value)
	return w
}

func (w *WhereBuilder) Eq(column string, value any) *WhereBuilder {
	return w.compare(column, "=", value)
}
func (w *WhereBuilder) Neq(column string, value any) *WhereBuilder {
	return w.compare(column, "<>", value)
}
func (w *WhereBuilder) Gt(column string, value any) *WhereBuilder {
	return w.compare(column, ">", value)
}
func (w *WhereBuilder) Gte(column string, value any) *WhereBuilder {
	return w.compare(column, ">=", value)
}
func (w *WhereBuilder) Lt(column string, value any) *WhereBuilder {
	return w.compare(column, "<", value)
}
func (w *WhereBuilder) Lte(column string, value any) *WhereBuilder {
	return w.compare(column, "<=", value)
}
func (w *WhereBuilder) Like(column string, pattern string) *WhereBuilder {
	return w.compare(column, "LIKE", pattern)
}

// MatchLiteral appends a case-sensitive contains, startsWith or endsWith
// condition. The literal is always bound as data, never as a LIKE pattern.
func (w *WhereBuilder) MatchLiteral(column, method, literal string) *WhereBuilder {
	if w.err != nil {
		return w
	}
	col, err := w.col(column)
	if err != nil {
		w.err = err
		return w
	}
	if method != "contains" && method != "startsWith" && method != "endsWith" {
		w.err = fmt.Errorf("%w: unsupported string predicate", ErrInvalidQuerySpec)
		return w
	}
	ph := w.nextPlaceholder()
	var clause string
	switch w.dialect.Engine {
	case EngineSQLite:
		// BLOB operands preserve byte semantics even with NOCASE columns.
		b := "CAST(" + col + " AS BLOB)"
		arg := "CAST(" + ph + " AS BLOB)"
		switch method {
		case "contains":
			clause = "instr(" + b + ", " + arg + ") > 0"
		case "startsWith":
			clause = "instr(" + b + ", " + arg + ") = 1"
		case "endsWith":
			if literal == "" {
				return w.IsNotNull(column)
			}
			clause = fmt.Sprintf("substr(%s, -%d) = %s", b, len(literal), arg)
		}
	case EngineMySQL:
		b := "CAST(" + col + " AS BINARY)"
		arg := "CAST(" + ph + " AS BINARY)"
		switch method {
		case "contains":
			clause = "LOCATE(" + arg + ", " + b + ") > 0"
		case "startsWith":
			clause = "LOCATE(" + arg + ", " + b + ") = 1"
		case "endsWith":
			clause = fmt.Sprintf("RIGHT(%s, %d) = %s", b, len(literal), arg)
		}
	case EnginePostgres:
		b := col + ` COLLATE "C"`
		switch method {
		case "contains":
			clause = "strpos(" + b + ", " + ph + ") > 0"
		case "startsWith":
			clause = "starts_with(" + b + ", " + ph + ")"
		case "endsWith":
			clause = fmt.Sprintf("right(%s, %d) = %s", b, utf8.RuneCountInString(literal), ph)
		}
	default:
		w.err = ErrInvalidQuerySpec
		return w
	}
	w.clauses = append(w.clauses, clause)
	w.args = append(w.args, literal)
	return w
}

// subBuilder creates a child WhereBuilder sharing the current argument offset
// so placeholder indices remain strictly contiguous across nested groups.
func (w *WhereBuilder) subBuilder() *WhereBuilder {
	sub := &WhereBuilder{
		dialect: w.dialect,
		alias:   w.alias,
	}
	if len(w.args) > 0 {
		sub.args = make([]any, len(w.args))
	}
	return sub
}

func (w *WhereBuilder) absorbSub(sub *WhereBuilder) (string, bool) {
	if sub.err != nil {
		w.err = sub.err
		return "", false
	}
	if len(sub.clauses) == 0 {
		return "", false
	}
	offset := len(w.args)
	w.args = append(w.args, sub.args[offset:]...)
	return strings.Join(sub.clauses, " AND "), true
}

// And groups predicates added by fn in parentheses. Empty groups are ignored.
func (w *WhereBuilder) And(fn func(*WhereBuilder)) *WhereBuilder {
	if w.err != nil || fn == nil {
		return w
	}
	sub := w.subBuilder()
	fn(sub)
	clause, ok := w.absorbSub(sub)
	if ok {
		w.clauses = append(w.clauses, "("+clause+")")
	}
	return w
}

// Or joins non-empty branches in parenthesized disjunction so outer Owner,
// Tenant, and SoftDelete AND predicates can never be bypassed by precedence.
func (w *WhereBuilder) Or(fns ...func(*WhereBuilder)) *WhereBuilder {
	if w.err != nil || len(fns) == 0 {
		return w
	}
	parts := make([]string, 0, len(fns))
	for _, fn := range fns {
		if fn == nil {
			continue
		}
		sub := w.subBuilder()
		fn(sub)
		clause, ok := w.absorbSub(sub)
		if w.err != nil {
			return w
		}
		if ok {
			parts = append(parts, "("+clause+")")
		}
	}
	if len(parts) == 0 {
		return w
	}
	w.clauses = append(w.clauses, "("+strings.Join(parts, " OR ")+")")
	return w
}

// Not negates predicates added by fn in parentheses. Nil or empty groups
// append "1 = 0" so an omitted negated predicate fails closed instead of
// matching every row.
func (w *WhereBuilder) Not(fn func(*WhereBuilder)) *WhereBuilder {
	if w.err != nil {
		return w
	}
	if fn == nil {
		w.clauses = append(w.clauses, "1 = 0")
		return w
	}
	sub := w.subBuilder()
	fn(sub)
	clause, ok := w.absorbSub(sub)
	if w.err != nil {
		return w
	}
	if !ok {
		w.clauses = append(w.clauses, "1 = 0")
		return w
	}
	w.clauses = append(w.clauses, "NOT ("+clause+")")
	return w
}

// AlwaysFalse appends "1 = 0".
func (w *WhereBuilder) AlwaysFalse() *WhereBuilder {
	if w.err != nil {
		return w
	}
	w.clauses = append(w.clauses, "1 = 0")
	return w
}

// AlwaysTrue appends "1 = 1".
func (w *WhereBuilder) AlwaysTrue() *WhereBuilder {
	if w.err != nil {
		return w
	}
	w.clauses = append(w.clauses, "1 = 1")
	return w
}

// In adds "<column> IN ($1, $2, ...)". An empty values slice adds "1 = 0" so
// empty IN lists never fail with invalid SQL or accidentally match all rows.
func (w *WhereBuilder) In(column string, values ...any) *WhereBuilder {
	if w.err != nil {
		return w
	}
	colSQL, err := w.col(column)
	if err != nil {
		w.err = err
		return w
	}
	if len(values) == 0 {
		w.clauses = append(w.clauses, "1 = 0")
		return w
	}
	phs := make([]string, len(values))
	for i, v := range values {
		phs[i] = w.nextPlaceholder()
		w.args = append(w.args, v)
	}
	w.clauses = append(w.clauses, colSQL+" IN ("+strings.Join(phs, ", ")+")")
	return w
}

// IsNull adds "<column> IS NULL".
func (w *WhereBuilder) IsNull(column string) *WhereBuilder {
	if w.err != nil {
		return w
	}
	colSQL, err := w.col(column)
	if err != nil {
		w.err = err
		return w
	}
	w.clauses = append(w.clauses, colSQL+" IS NULL")
	return w
}

// IsNotNull adds "<column> IS NOT NULL".
func (w *WhereBuilder) IsNotNull(column string) *WhereBuilder {
	if w.err != nil {
		return w
	}
	colSQL, err := w.col(column)
	if err != nil {
		w.err = err
		return w
	}
	w.clauses = append(w.clauses, colSQL+" IS NOT NULL")
	return w
}

// KeysetAfter appends a parenthesized lexicographic disjunction implementing
// keyset pagination strictly after terms across PostgreSQL, MySQL, and SQLite
// without relying on row-value comparisons.
// For (c0 DESC, c1 ASC) it emits:
// ((c0 < $1) OR (c0 = $2 AND c1 > $3))
// Values of type time.Time are converted via TimestampParam(w.dialect, t).
func (w *WhereBuilder) KeysetAfter(terms ...KeysetBound) *WhereBuilder {
	if w.err != nil {
		return w
	}
	if len(terms) == 0 {
		w.err = fmt.Errorf("%w: keyset requires at least one bound", ErrInvalidQuerySpec)
		return w
	}
	cols := make([]string, len(terms))
	vals := make([]any, len(terms))
	for i, term := range terms {
		col := strings.TrimSpace(term.Field)
		if col == "" {
			w.err = fmt.Errorf("%w: keyset bound column is required", ErrInvalidQuerySpec)
			return w
		}
		if term.Value == nil {
			w.err = fmt.Errorf("%w: keyset bound value for %q must not be nil", ErrInvalidQuerySpec, col)
			return w
		}
		val := term.Value
		if ts, ok := val.(time.Time); ok {
			val = TimestampParam(w.dialect, ts)
		}
		cols[i] = col
		vals[i] = val
	}
	fns := make([]func(*WhereBuilder), len(terms))
	for i := range terms {
		idx := i
		fns[idx] = func(sub *WhereBuilder) {
			for j := range idx {
				sub.Eq(cols[j], vals[j])
			}
			if terms[idx].Desc {
				sub.Lt(cols[idx], vals[idx])
			} else {
				sub.Gt(cols[idx], vals[idx])
			}
		}
	}
	return w.Or(fns...)
}

// Build returns the combined WHERE clause (without the leading "WHERE" keyword)
// and ordered arguments.
func (w *WhereBuilder) Build() (string, []any, error) {
	if w.err != nil {
		return "", nil, w.err
	}
	if len(w.clauses) == 0 {
		return "", nil, nil
	}
	argsCopy := make([]any, len(w.args))
	copy(argsCopy, w.args)
	return strings.Join(w.clauses, " AND "), argsCopy, nil
}

// QuerySpec defines a dialect-neutral query over one table with automatic
// trusted Owner isolation, typed business datafilters, allowlisted sorting, and
// bounded pagination.
type QuerySpec struct {
	Table            string
	Alias            string
	Columns          []string
	OwnerMode        OwnerMode
	SoftDeleteColumn string
	Filters          []FilterPredicate
	AllowedSorts     map[string]string
	Sorts            []SortField
	Limit            int
	Offset           int
	MaxLimit         int
	MaxOffset        int
	KeysetAfter      []KeysetBound
	Where            func(*WhereBuilder)
	// Lock appends an engine row-locking clause to BuildSelect; see RowLock.
	// Locked SELECTs must run through QueryWrite/QueryRowWrite (Query and
	// QueryRow helpers do so). BuildCount rejects a locked spec.
	Lock RowLock
}

func (q QuerySpec) effectiveMaxLimit() int {
	if q.MaxLimit > 0 {
		return q.MaxLimit
	}
	return DefaultMaxLimit
}

func (q QuerySpec) effectiveMaxOffset() (int, error) {
	if q.MaxOffset < 0 {
		return 0, fmt.Errorf("%w: max offset must be >= 0, got %d", ErrInvalidQuerySpec, q.MaxOffset)
	}
	if q.MaxOffset > 0 {
		return q.MaxOffset, nil
	}
	return DefaultMaxOffset, nil
}

func (q QuerySpec) tableSQL(d Dialect) (string, error) {
	table := strings.TrimSpace(q.Table)
	if table == "" {
		return "", fmt.Errorf("%w: table name is required", ErrInvalidQuerySpec)
	}
	t := d.Identifier(table)
	if alias := strings.TrimSpace(q.Alias); alias != "" {
		return t + " AS " + d.Identifier(alias), nil
	}
	return t, nil
}

func (q QuerySpec) columnPrefix(d Dialect) string {
	if alias := strings.TrimSpace(q.Alias); alias != "" {
		return d.Identifier(alias) + "."
	}
	return ""
}

func (q QuerySpec) buildWhere(ctx context.Context, d Dialect, initialArgOffset int, includeKeyset bool) (string, []any, error) {
	wb := NewWhereBuilder(d, q.Alias)
	if wb.err != nil {
		return "", nil, wb.err
	}
	if initialArgOffset > 0 {
		wb.args = make([]any, initialArgOffset)
	}
	wb.ApplyOwner(ctx, q.OwnerMode)
	wb.ApplySoftDelete(ctx, q.SoftDeleteColumn)
	for _, f := range q.Filters {
		wb.ApplyFilterPredicate(ctx, f)
	}
	if q.Where != nil {
		q.Where(wb)
	}
	if includeKeyset && len(q.KeysetAfter) > 0 {
		if len(q.Sorts) < len(q.KeysetAfter) {
			return "", nil, fmt.Errorf("%w: keyset bounds (%d) exceed sort prefix (%d)", ErrInvalidQuerySpec, len(q.KeysetAfter), len(q.Sorts))
		}
		resolved := make([]KeysetBound, len(q.KeysetAfter))
		for i, k := range q.KeysetAfter {
			col, ok := q.AllowedSorts[k.Field]
			if !ok || strings.TrimSpace(col) == "" {
				return "", nil, fmt.Errorf("%w: keyset field %q is not allowlisted", ErrDisallowedSort, k.Field)
			}
			if q.Sorts[i].Field != k.Field || q.Sorts[i].Desc != k.Desc {
				return "", nil, fmt.Errorf("%w: keyset bound %d (%s desc=%v) must match sort prefix (%s desc=%v)",
					ErrInvalidQuerySpec, i, k.Field, k.Desc, q.Sorts[i].Field, q.Sorts[i].Desc)
			}
			resolved[i] = KeysetBound{Field: col, Desc: k.Desc, Value: k.Value}
		}
		wb.KeysetAfter(resolved...)
	}
	clause, allArgs, err := wb.Build()
	if err != nil {
		return "", nil, err
	}
	return clause, allArgs[initialArgOffset:], nil
}

// BuildSelect generates a SELECT statement with automatic Owner, DataFilter,
// allowlisted ORDER BY, and bounded LIMIT/OFFSET.
func (q QuerySpec) BuildSelect(ctx context.Context, d Dialect) (string, []any, error) {
	if d.Placeholder == nil || d.Identifier == nil {
		return "", nil, fmt.Errorf("%w: invalid dialect", ErrInvalidQuerySpec)
	}
	if len(q.Columns) == 0 {
		return "", nil, fmt.Errorf("%w: at least one column is required", ErrInvalidQuerySpec)
	}
	tableSQL, err := q.tableSQL(d)
	if err != nil {
		return "", nil, err
	}
	maxLimit := q.effectiveMaxLimit()
	if q.Limit < 0 || q.Limit > maxLimit {
		return "", nil, fmt.Errorf("%w: limit %d outside [0, %d]", ErrInvalidQuerySpec, q.Limit, maxLimit)
	}
	maxOffset, err := q.effectiveMaxOffset()
	if err != nil {
		return "", nil, err
	}
	if q.Offset < 0 || q.Offset > maxOffset {
		return "", nil, fmt.Errorf("%w: offset %d outside [0, %d]", ErrInvalidQuerySpec, q.Offset, maxOffset)
	}
	if len(q.KeysetAfter) > 0 && q.Offset > 0 {
		return "", nil, fmt.Errorf("%w: keyset and offset are mutually exclusive", ErrInvalidQuerySpec)
	}
	lockClause, err := d.RowLockClause(q.Lock)
	if err != nil {
		return "", nil, err
	}

	prefix := q.columnPrefix(d)
	cols := make([]string, len(q.Columns))
	for i, c := range q.Columns {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			return "", nil, fmt.Errorf("%w: empty select column", ErrInvalidQuerySpec)
		}
		cols[i] = prefix + d.Identifier(trimmed)
	}

	whereSQL, args, err := q.buildWhere(ctx, d, 0, true)
	if err != nil {
		return "", nil, err
	}

	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(strings.Join(cols, ", "))
	b.WriteString(" FROM ")
	b.WriteString(tableSQL)
	if whereSQL != "" {
		b.WriteString(" WHERE ")
		b.WriteString(whereSQL)
	}

	if len(q.Sorts) > 0 {
		orders := make([]string, len(q.Sorts))
		for i, s := range q.Sorts {
			col, ok := q.AllowedSorts[s.Field]
			if !ok || strings.TrimSpace(col) == "" {
				return "", nil, fmt.Errorf("%w: sort field %q is not allowlisted", ErrDisallowedSort, s.Field)
			}
			dir := "ASC"
			if s.Desc {
				dir = "DESC"
			}
			orders[i] = prefix + d.Identifier(col) + " " + dir
		}
		b.WriteString(" ORDER BY ")
		b.WriteString(strings.Join(orders, ", "))
	}

	limit := q.Limit
	if limit == 0 {
		limit = maxLimit
	}
	b.WriteString(" LIMIT ")
	b.WriteString(d.Placeholder(len(args) + 1))
	args = append(args, limit)
	if q.Offset > 0 {
		b.WriteString(" OFFSET ")
		b.WriteString(d.Placeholder(len(args) + 1))
		args = append(args, q.Offset)
	}
	b.WriteString(lockClause)
	return b.String(), args, nil
}

// BuildCount generates a SELECT COUNT(*) statement with automatic Owner and
// DataFilter predicates.
func (q QuerySpec) BuildCount(ctx context.Context, d Dialect) (string, []any, error) {
	if d.Placeholder == nil || d.Identifier == nil {
		return "", nil, fmt.Errorf("%w: invalid dialect", ErrInvalidQuerySpec)
	}
	if q.Lock != RowLockNone {
		return "", nil, fmt.Errorf("%w: COUNT cannot take a row lock", ErrInvalidQuerySpec)
	}
	tableSQL, err := q.tableSQL(d)
	if err != nil {
		return "", nil, err
	}
	whereSQL, args, err := q.buildWhere(ctx, d, 0, false)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	b.WriteString("SELECT COUNT(*) FROM ")
	b.WriteString(tableSQL)
	if whereSQL != "" {
		b.WriteString(" WHERE ")
		b.WriteString(whereSQL)
	}
	return b.String(), args, nil
}

func isProtectedOwnerColumn(col string, mode OwnerMode) bool {
	lower := strings.ToLower(strings.TrimSpace(col))
	switch mode {
	case OwnerModeTenantOnly:
		return lower == "tenant_id"
	default:
		return lower == "tenant_id" || lower == "scope_kind" || lower == "scope_id"
	}
}

// BuildOptimisticUpdate generates an UPDATE statement that enforces trusted
// Owner isolation, active datafilters, expectedVersion >= 1, and increments
// versionCol by 1 atomically in SQL.
func (q QuerySpec) BuildOptimisticUpdate(
	ctx context.Context,
	d Dialect,
	sets []ColumnValue,
	versionCol string,
	expectedVersion int64,
) (string, []any, error) {
	if d.Placeholder == nil || d.Identifier == nil {
		return "", nil, fmt.Errorf("%w: invalid dialect", ErrInvalidQuerySpec)
	}
	if err := domain.ValidateNextVersion(expectedVersion); err != nil {
		return "", nil, err
	}
	if len(sets) == 0 {
		return "", nil, fmt.Errorf("%w: update requires at least one column assignment", ErrInvalidQuerySpec)
	}
	vCol := strings.TrimSpace(versionCol)
	if vCol == "" {
		vCol = "version"
	}
	if isProtectedOwnerColumn(vCol, q.OwnerMode) {
		return "", nil, fmt.Errorf("%w: version column cannot be owner column %q", ErrInvalidQuerySpec, vCol)
	}
	table := strings.TrimSpace(q.Table)
	if table == "" {
		return "", nil, fmt.Errorf("%w: table name is required", ErrInvalidQuerySpec)
	}

	args := make([]any, 0, len(sets)+8)
	setParts := make([]string, 0, len(sets)+1)
	for _, cv := range sets {
		col := strings.TrimSpace(cv.Column)
		if col == "" {
			return "", nil, fmt.Errorf("%w: empty update column", ErrInvalidQuerySpec)
		}
		if isProtectedOwnerColumn(col, q.OwnerMode) {
			return "", nil, fmt.Errorf("%w: cannot update owner column %q", ErrInvalidQuerySpec, col)
		}
		if strings.EqualFold(col, vCol) {
			return "", nil, fmt.Errorf("%w: cannot manually update version column %q", ErrInvalidQuerySpec, col)
		}
		setParts = append(setParts, d.Identifier(col)+" = "+d.Placeholder(len(args)+1))
		args = append(args, cv.Value)
	}
	vIdent := d.Identifier(vCol)
	setParts = append(setParts, vIdent+" = "+vIdent+" + 1")

	updateSpec := q
	updateSpec.Alias = ""
	origWhere := updateSpec.Where
	updateSpec.Where = func(wb *WhereBuilder) {
		wb.ExpectedVersion(vCol, expectedVersion)
		if origWhere != nil {
			origWhere(wb)
		}
	}
	whereSQL, whereArgs, err := updateSpec.buildWhere(ctx, d, len(args), false)
	if err != nil {
		return "", nil, err
	}
	args = append(args, whereArgs...)

	var b strings.Builder
	b.WriteString("UPDATE ")
	b.WriteString(d.Identifier(table))
	b.WriteString(" SET ")
	b.WriteString(strings.Join(setParts, ", "))
	b.WriteString(" WHERE ")
	b.WriteString(whereSQL)
	return b.String(), args, nil
}
