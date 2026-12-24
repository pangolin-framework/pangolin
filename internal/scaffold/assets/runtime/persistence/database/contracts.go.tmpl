// Package database defines the driver-neutral data access Port shared by the
// PostgreSQL, MySQL and SQLite adapters. Signatures expose only standard
// library, UOW and scope types; pgx, MySQL and SQLite driver types never leak.
// Backends without engine-level guarantees (for example PostgreSQL row-level
// security) must fail closed through Capabilities admission.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Capabilities is the truthful admission contract of one backend. It reports
// what the database engine itself enforces. The UOW guard layer (read-only
// views, transaction requirements, busy checks) is additional on every backend
// and is never advertised here.
type Capabilities struct {
	// Backend identifies the adapter, for example "postgres".
	Backend string
	// RowLevelSecurity reports engine-enforced tenant/owner isolation as
	// provided by FORCE RLS on PostgreSQL. MySQL and SQLite report false.
	RowLevelSecurity bool
	// TransactionReadOnly reports engine-enforced read-only transactions
	// (BEGIN READ ONLY / START TRANSACTION READ ONLY). SQLite reports
	// false; its query_only PRAGMA is connection scoped and would poison
	// pooled connections.
	TransactionReadOnly bool
	// Isolations lists every isolation level the backend can honor. An
	// empty list means only the default level is admitted.
	Isolations []uow.Isolation
	// RowLockWaitOptions reports engine support for NOWAIT and SKIP LOCKED
	// row-lock variants (PostgreSQL, MySQL 8+). SQLite reports false; it
	// serializes ReadWrite transactions instead of locking rows.
	RowLockWaitOptions bool
	// TransactionAdvisoryLock reports transaction-scoped advisory locks
	// released automatically on COMMIT/ROLLBACK (PostgreSQL
	// pg_advisory_xact_lock). MySQL GET_LOCK is session-scoped and reports
	// false; SQLite reports false.
	TransactionAdvisoryLock bool
}

// Supports reports whether the backend can enforce the requested level.
func (c Capabilities) Supports(level uow.Isolation) bool {
	for _, supported := range c.Isolations {
		if supported == level {
			return true
		}
	}
	return false
}

var (
	// ErrCapabilityRequired fails closed when a requirement has no truthful
	// support on the requested backend.
	ErrCapabilityRequired = errors.New("DATABASE_CAPABILITY_REQUIRED")
	// ErrIsolationUnsupported fails closed when a backend cannot enforce a
	// requested isolation level instead of silently downgrading it.
	ErrIsolationUnsupported = errors.New("DATABASE_ISOLATION_UNSUPPORTED")
)

// Requirements declares what a caller needs from a backend before it is
// allowed to run. Admit rejects unsupported combinations; a backend never
// silently promises an engine guarantee it does not have.
type Requirements struct {
	RowLevelSecurity        bool
	TransactionReadOnly     bool
	Isolation               uow.Isolation
	RowLockWaitOptions      bool
	TransactionAdvisoryLock bool
}

// Admit validates requirements against a truthful capability set and fails
// closed on the first unsupported one.
func Admit(c Capabilities, r Requirements) error {
	var missing []string
	if r.RowLevelSecurity && !c.RowLevelSecurity {
		missing = append(missing, "row-level-security")
	}
	if r.TransactionReadOnly && !c.TransactionReadOnly {
		missing = append(missing, "transaction-read-only")
	}
	if r.Isolation != uow.IsolationDefault && !c.Supports(r.Isolation) {
		missing = append(missing, "isolation-"+isolationName(r.Isolation))
	}
	if r.RowLockWaitOptions && !c.RowLockWaitOptions {
		missing = append(missing, "row-lock-wait-options")
	}
	if r.TransactionAdvisoryLock && !c.TransactionAdvisoryLock {
		missing = append(missing, "transaction-advisory-lock")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: backend %s lacks %s", ErrCapabilityRequired, c.Backend, strings.Join(missing, ","))
	}
	return nil
}

func isolationName(level uow.Isolation) string {
	switch level {
	case uow.ReadCommitted:
		return "read-committed"
	case uow.RepeatableRead:
		return "repeatable-read"
	case uow.Serializable:
		return "serializable"
	default:
		return "default"
	}
}

// Engine identifies one SQL database engine family for dialect-neutral SQL
// generation and configuration-driven database portability.
type Engine string

const (
	EnginePostgres Engine = "postgres"
	EngineMySQL    Engine = "mysql"
	EngineSQLite   Engine = "sqlite"
)

var (
	// ErrUnsupportedEngine reports an unknown or unconfigured SQL engine name.
	ErrUnsupportedEngine = errors.New("DATABASE_UNSUPPORTED_ENGINE")
	// ErrUniqueViolation is the engine-neutral sentinel for unique / primary
	// key constraint violations across PostgreSQL, MySQL, and SQLite.
	ErrUniqueViolation = errors.New("DATABASE_UNIQUE_VIOLATION")
)

// Dialect carries the SQL generation differences between backends. It is
// data, not a feature claim; capabilities live in Capabilities.
type Dialect struct {
	// Engine identifies the SQL engine ("postgres", "mysql", "sqlite").
	Engine Engine
	// Placeholder renders the n-th (1-based) argument marker.
	Placeholder func(n int) string
	// Identifier quotes an identifier chain, for example schema.table.
	Identifier func(parts ...string) string
	// PostgresRLSMode carries the configured PostgreSQL RLS mode ("enforced"
	// default, or "app_only") so dialect-aware stores skip set_config cleanly.
	PostgresRLSMode RLSMode
}

// WithRLSMode returns a copy of d configured with mode when d is PostgreSQL.
func (d Dialect) WithRLSMode(mode RLSMode) Dialect {
	if d.Effective().Engine != EnginePostgres {
		return d
	}
	d.PostgresRLSMode = mode.Effective()
	return d
}

// EffectiveRLSMode returns d's PostgreSQL RLS mode, defaulting to RLSEnforced.
func (d Dialect) EffectiveRLSMode() RLSMode {
	if d.Engine != "" && d.Engine != EnginePostgres {
		return RLSEnforced
	}
	return d.PostgresRLSMode.Effective()
}

// Effective returns d normalized so a zero-value Dialect defaults to
// PostgresDialect for backward compatibility with existing PostgreSQL callers.
func (d Dialect) Effective() Dialect {
	if d.Engine == "" || d.Placeholder == nil || d.Identifier == nil {
		if d.Engine != "" {
			if resolved, err := DialectForEngine(string(d.Engine)); err == nil {
				if resolved.Engine == EnginePostgres {
					resolved.PostgresRLSMode = d.PostgresRLSMode
				}
				return resolved
			}
		}
		out := PostgresDialect
		out.PostgresRLSMode = d.PostgresRLSMode
		return out
	}
	return d
}

// Table formats a logical (schema, table) pair for the active engine.
// PostgreSQL uses multi-schema qualification ("schema"."table"); MySQL and
// SQLite use flat single-database names (`schema_table`) so deployments never
// need extra CREATE DATABASE or ATTACH privileges.
func (d Dialect) Table(schema, table string) string {
	eff := d.Effective()
	if schema == "" {
		return eff.Identifier(table)
	}
	if eff.Engine == EnginePostgres {
		return eff.Identifier(schema, table)
	}
	return eff.Identifier(schema + "_" + table)
}

// Placeholders renders a comma-separated list of count positional placeholders
// starting at start (1-based).
func (d Dialect) Placeholders(start, count int) string {
	eff := d.Effective()
	parts := make([]string, count)
	for i := 0; i < count; i++ {
		parts[i] = eff.Placeholder(start + i)
	}
	return strings.Join(parts, ",")
}

// InsertIgnoreSQL builds a dialect-neutral idempotent INSERT statement:
//   - PostgreSQL: INSERT INTO <table>(<cols>) VALUES($1,...) ON CONFLICT DO NOTHING
//   - MySQL:      INSERT IGNORE INTO <table>(<cols>) VALUES(?,...)
//   - SQLite:     INSERT OR IGNORE INTO <table>(<cols>) VALUES(?,...)
func (d Dialect) InsertIgnoreSQL(tableExpr string, cols []string) string {
	eff := d.Effective()
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = eff.Identifier(c)
	}
	colList := strings.Join(quotedCols, ",")
	ph := eff.Placeholders(1, len(cols))
	switch eff.Engine {
	case EngineMySQL:
		return fmt.Sprintf("INSERT IGNORE INTO %s(%s) VALUES(%s)", tableExpr, colList, ph)
	case EngineSQLite:
		return fmt.Sprintf("INSERT OR IGNORE INTO %s(%s) VALUES(%s)", tableExpr, colList, ph)
	default:
		return fmt.Sprintf("INSERT INTO %s(%s) VALUES(%s) ON CONFLICT DO NOTHING", tableExpr, colList, ph)
	}
}

// sqliteTimeLayout is fixed-width UTC ISO-8601 so SQLite string comparisons
// (<=, >, ORDER BY) always match exact chronological order.
const sqliteTimeLayout = "2006-01-02T15:04:05.000000000Z"

// TimestampParam formats t as a UTC parameter suitable for d's SQL engine.
func TimestampParam(d Dialect, t time.Time) any {
	utc := t.UTC()
	if d.Effective().Engine == EngineSQLite {
		return utc.Format(sqliteTimeLayout)
	}
	return utc
}

// ParseTimestamp converts a scanned timestamp value from PostgreSQL, MySQL
// (with or without parseTime=true), or SQLite into a UTC time.Time.
func ParseTimestamp(v any) (time.Time, error) {
	switch tv := v.(type) {
	case time.Time:
		return tv.UTC(), nil
	case []byte:
		return parseTimestampString(string(tv))
	case string:
		return parseTimestampString(tv)
	default:
		return time.Time{}, fmt.Errorf("database: unsupported timestamp type %T", v)
	}
}

func parseTimestampString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{
		sqliteTimeLayout,
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.Parse(layout, s); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("database: unparseable timestamp %q", s)
}

// ParseBool converts a scanned boolean value from PostgreSQL, MySQL, or SQLite.
func ParseBool(v any) (bool, error) {
	switch bv := v.(type) {
	case bool:
		return bv, nil
	case int64:
		return bv != 0, nil
	case uint64:
		return bv != 0, nil
	case []byte:
		s := strings.TrimSpace(strings.ToLower(string(bv)))
		return s == "1" || s == "true" || s == "t", nil
	case string:
		s := strings.TrimSpace(strings.ToLower(bv))
		return s == "1" || s == "true" || s == "t", nil
	default:
		return false, fmt.Errorf("database: unsupported bool type %T", v)
	}
}

var (
	// PostgresDialect renders $N placeholders and double-quoted identifiers.
	PostgresDialect = Dialect{
		Engine:      EnginePostgres,
		Placeholder: func(n int) string { return fmt.Sprintf("$%d", n) },
		Identifier: func(parts ...string) string {
			quoted := make([]string, len(parts))
			for i, part := range parts {
				quoted[i] = `"` + strings.ReplaceAll(part, `"`, `""`) + `"`
			}
			return strings.Join(quoted, ".")
		},
	}
	// MySQLDialect renders ? placeholders and backtick-quoted identifiers.
	MySQLDialect = Dialect{
		Engine:      EngineMySQL,
		Placeholder: func(int) string { return "?" },
		Identifier: func(parts ...string) string {
			quoted := make([]string, len(parts))
			for i, part := range parts {
				quoted[i] = "`" + strings.ReplaceAll(part, "`", "``") + "`"
			}
			return strings.Join(quoted, ".")
		},
	}
	// SQLiteDialect renders ? placeholders and backtick-quoted identifiers.
	SQLiteDialect = Dialect{
		Engine:      EngineSQLite,
		Placeholder: func(int) string { return "?" },
		Identifier: func(parts ...string) string {
			quoted := make([]string, len(parts))
			for i, part := range parts {
				quoted[i] = "`" + strings.ReplaceAll(part, "`", "``") + "`"
			}
			return strings.Join(quoted, ".")
		},
	}
	// DollarDialect is a compatibility alias for PostgresDialect.
	DollarDialect = PostgresDialect
	// QuestionDialect is a compatibility alias for MySQLDialect (? + backticks).
	QuestionDialect = MySQLDialect
)

// DialectForEngine resolves a SQL engine name ("postgres", "postgresql",
// "pgx", "mysql", "sqlite", "sqlite3") into its canonical Dialect so
// enterprise deployments can switch SQL engines purely through configuration
// without modifying business or repository code.
func DialectForEngine(name string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "postgres", "postgresql", "pgx":
		return PostgresDialect, nil
	case "mysql", "mariadb":
		return MySQLDialect, nil
	case "sqlite", "sqlite3":
		return SQLiteDialect, nil
	default:
		return Dialect{}, fmt.Errorf("%w: %q (supported: postgres, mysql, sqlite)", ErrUnsupportedEngine, name)
	}
}

// DialectFromConfig reads the configured SQL engine from r (defaulting key to
// "database.driver" when empty) and resolves its Dialect.
func DialectFromConfig(r config.Reader, key string) (Dialect, error) {
	if r == nil {
		return Dialect{}, fmt.Errorf("%w: nil config.Reader", ErrUnsupportedEngine)
	}
	if strings.TrimSpace(key) == "" {
		key = "database.driver"
	}
	raw, ok := r.Lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return Dialect{}, fmt.Errorf("%w: missing configuration key %q", ErrUnsupportedEngine, key)
	}
	d, err := DialectForEngine(raw)
	if err != nil {
		return Dialect{}, err
	}
	if d.Engine == EnginePostgres {
		mode, err := RLSModeFromConfig(r, "database.postgres.rls_mode")
		if err != nil {
			return Dialect{}, err
		}
		d = d.WithRLSMode(mode)
	}
	return d, nil
}

// IsUniqueViolation reports whether err represents a unique or primary-key
// constraint violation on PostgreSQL (SQLSTATE 23505), MySQL (Error 1062),
// SQLite (UNIQUE/PRIMARY KEY constraint failed), or ErrUniqueViolation.
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUniqueViolation) {
		return true
	}
	var sqlState interface{ SQLState() string }
	if errors.As(err, &sqlState) && sqlState.SQLState() == "23505" {
		return true
	}
	return matchUniqueViolationMessage(err)
}

func matchUniqueViolationMessage(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "sqlstate 23505") ||
		strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "error 1062") ||
		strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "unique constraint failed") ||
		strings.Contains(msg, "sqlite_constraint_unique") ||
		strings.Contains(msg, "sqlite_constraint_primarykey") {
		return true
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, sub := range multi.Unwrap() {
			if matchUniqueViolationMessage(sub) {
				return true
			}
		}
		return false
	}
	return matchUniqueViolationMessage(errors.Unwrap(err))
}

// Resource is the driver-neutral UOW resource Port. Begin installs the
// guarded Executor in the returned context; only the Manager completes the
// returned transaction.
type Resource interface {
	Begin(context.Context, uow.EffectiveOptions) (context.Context, uow.Transaction, error)
	// DatabaseKey identifies the single database of this resource.
	DatabaseKey() string
	// RequiresTransaction reports whether reads also need transactions,
	// which is true only for transaction-local RLS backends.
	RequiresTransaction() bool
	// Capabilities returns the truthful admission contract.
	Capabilities() Capabilities
	// Dialect returns the SQL generation rules of this backend.
	Dialect() Dialect
}

// ExecResult is the neutral statement result.
type ExecResult struct {
	RowsAffected int64
	LastInsertID int64
}

// Row scans at most one row. Scan may be called only once; a row that is
// never scanned keeps the unit of work busy and the transaction rolls back.
type Row interface {
	Scan(dest ...any) error
}

// Rows iterates a guarded cursor. Close is mandatory; unclosed cursors keep
// the unit of work busy and the transaction rolls back. Err reports the
// cursor's failure once iteration ended.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

// ColumnRows is the metadata contract implemented by all built-in cursors.
// Names preserve result order, including aliases and duplicate labels.
type ColumnRows interface {
	Rows
	Columns() ([]string, error)
}

// ColumnTypeRows optionally exposes database/sql types. Native pgx has no
// database/sql ColumnType and does not advertise this capability.
type ColumnTypeRows interface {
	ColumnRows
	ColumnTypes() ([]*sql.ColumnType, error)
}

// Executor never exposes Begin, Commit, Rollback or raw connections. Exec, QueryRowWrite, and
// QueryWrite carry explicit write intent and require a read-write
// transaction. Query and QueryRow are for read SQL by caller contract. This
// intent API is not an arbitrary-SQL sandbox: a caller can still misuse a
// read method with a mutating statement, and not every engine enforces
// transaction-level read-only mode.
type Executor interface {
	// DatabaseKey is the resource identity this executor is bound to.
	DatabaseKey() string
	// Exec runs a write statement and requires a read-write transaction.
	Exec(ctx context.Context, query string, args ...any) (ExecResult, error)
	// QueryRowWrite runs a write statement that returns one row (for example
	// INSERT ... RETURNING). It is guarded as a write before SQL is sent.
	QueryRowWrite(ctx context.Context, query string, args ...any) Row
	// QueryWrite runs a write statement that returns rows and is guarded as a
	// write before SQL is sent.
	QueryWrite(ctx context.Context, query string, args ...any) (Rows, error)
	// Query runs a read cursor. The caller must use read SQL; this is not an
	// engine-enforced SQL classifier.
	Query(ctx context.Context, query string, args ...any) (Rows, error)
	// QueryRow runs a read single-row statement; it reports a missing
	// row as sql.ErrNoRows on Scan, not as a returned error.
	QueryRow(ctx context.Context, query string, args ...any) Row
}

// Binder is implemented by values a Resource installs under the executor key.
// Bind returns a fresh executor view bound to the caller's operation context,
// exactly like postgres.Current: a Required child context inherits the same
// session and receives its own view, and an ended view fails closed forever.
// A view is never rebound to a different session.
type Binder interface {
	DatabaseKey() string
	Bind(context.Context) (Executor, error)
}

var executorVar = ambient.New[Binder]()

// WithExecutor installs the session-owned binder of the active resource in
// the operation context. Only Resource implementations call it.
func WithExecutor(ctx context.Context, b Binder) context.Context {
	ctx = executorVar.With(ctx, b)
	return uow.AttachSlot(ctx, executorVar)
}

// Current returns a guarded executor view of the current unit of work,
// bound to ctx. It fails outside an active unit of work, on the wrong
// resource and after the work context has ended.
func Current(ctx context.Context) (Executor, error) {
	if err := uow.Check(ctx, false); err != nil {
		return nil, err
	}
	b, ok := executorVar.Current(ctx)
	if !ok || b == nil {
		return nil, uow.Fail(ctx, uow.ErrResourceMismatch)
	}
	if err := uow.CheckResource(ctx, b.DatabaseKey(), false); err != nil {
		return nil, err
	}
	return b.Bind(ctx)
}

// ErrNoRows is the neutral sentinel for a missing row result. Adapters map
// their driver's sentinel onto it; it is compatible with sql.ErrNoRows.
var ErrNoRows = sql.ErrNoRows
