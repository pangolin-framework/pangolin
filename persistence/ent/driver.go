// Package ent binds Ent SQL clients to framework-managed units of work.
// Driver is stateless and may be shared. NewDriver never opens a connection.
package ent

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"sync/atomic"

	"entgo.io/ent/dialect"
	es "entgo.io/ent/dialect/sql"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

var (
	ErrMetadata  = errors.New("ENT_METADATA_UNAVAILABLE")
	ErrArguments = errors.New("ENT_INVALID_ARGUMENTS")
)

type Driver struct{ name string }

var _ dialect.Driver = (*Driver)(nil)

func NewDriver(d database.Dialect) (*Driver, error) {
	switch d.Engine {
	case database.EngineSQLite:
		return &Driver{dialect.SQLite}, nil
	case database.EngineMySQL:
		return &Driver{dialect.MySQL}, nil
	case database.EnginePostgres:
		return &Driver{dialect.Postgres}, nil
	default:
		return nil, uow.ErrOptionsInvalid
	}
}

func (d *Driver) Dialect() string { return d.name }

func (d *Driver) Close() error { return nil }

type result struct{ database.ExecResult }

func (r result) LastInsertId() (int64, error) { return r.LastInsertID, nil }

func (r result) RowsAffected() (int64, error) { return r.ExecResult.RowsAffected, nil }

func (d *Driver) Exec(ctx context.Context, q string, args, v any) error {
	x, e := database.Current(ctx)
	if e != nil {
		return e
	}
	a, ok := args.([]any)
	dst, valid := v.(*sql.Result)
	if !ok && args != nil || v != nil && (!valid || dst == nil) {
		return uow.Fail(ctx, ErrArguments)
	}
	res, e := x.Exec(ctx, q, a...)
	if e != nil {
		return e
	}
	if dst != nil {
		*dst = result{res}
	}
	return nil
}

type rows struct{ database.ColumnRows }

func (r rows) Close() error { r.ColumnRows.Close(); return r.Err() }

func (r rows) NextResultSet() bool { return false }

func (r rows) ColumnTypes() ([]*sql.ColumnType, error) {
	if typed, ok := r.ColumnRows.(database.ColumnTypeRows); ok {
		return typed.ColumnTypes()
	}
	return nil, ErrMetadata
}

// Match keyword boundaries even beside parentheses, newlines or tabs.
// The driver never rewrites SQL or infers safety from a partial prefix.
var lockingSelect = regexp.MustCompile(`(?i)\b(?:INTO|FOR\s+(?:(?:NO\s+)?KEY\s+)?(?:UPDATE|SHARE)|LOCK\s+IN\s+SHARE\s+MODE)\b`)

// Only the single SELECT shape emitted by Ent is read-intent. Treat CTEs,
// batched SQL, locking reads and unknown forms conservatively as writes.
// Like Executor.Query, this adapter is for trusted SQL, not a SQL sandbox.
func readQuery(query string) bool {
	q := strings.TrimSpace(query)
	if len(q) < 7 || !strings.EqualFold(q[:7], "SELECT ") {
		return false
	}
	// Mask complete SQL literals and quoted identifiers, including doubled
	// delimiters. Reject ambiguous escape modes and dollar-quoted strings.
	var plain strings.Builder
	for i := 0; i < len(q); i++ {
		ch := q[i]
		switch ch {
		case '\'', '"', '`':
			plain.WriteString(" ident ")
			for {
				i++
				if i >= len(q) || q[i] == '\\' {
					return false
				}
				if q[i] != ch {
					continue
				}
				if i+1 < len(q) && q[i+1] == ch {
					i++
					continue
				}
				break
			}
		case ';', '#', '\\':
			return false
		default:
			if ch == '$' && (i+1 == len(q) || q[i+1] < '0' || q[i+1] > '9') {
				return false
			}
			if strings.HasPrefix(q[i:], "--") || strings.HasPrefix(q[i:], "/*") {
				return false
			}
			plain.WriteByte(ch)
		}
	}
	return !lockingSelect.MatchString(plain.String())
}

func (d *Driver) Query(ctx context.Context, q string, args, v any) error {
	x, e := database.Current(ctx)
	if e != nil {
		return e
	}
	dst, ok := v.(*es.Rows)
	a, valid := args.([]any)
	if !ok || dst == nil || !valid && args != nil {
		return uow.Fail(ctx, ErrArguments)
	}
	run := x.QueryWrite
	if readQuery(q) {
		run = x.Query
	}
	rs, e := run(ctx, q, a...)
	if e != nil {
		return e
	}
	cols, ok := rs.(database.ColumnRows)
	if !ok {
		rs.Close()
		return uow.Fail(ctx, errors.Join(ErrMetadata, rs.Err()))
	}
	dst.ColumnScanner = rows{cols}
	return nil
}

// Tx borrows the current transactional scope. Commit never ends the root.
func (d *Driver) Tx(ctx context.Context) (dialect.Tx, error) {
	if _, err := database.Current(ctx); err != nil {
		return nil, err
	}
	sc, ok := uow.Current(ctx)
	if !ok {
		return nil, uow.ErrClosed
	}
	if !sc.Options().Transactional {
		return nil, uow.Fail(ctx, uow.ErrTransactionRequired)
	}
	return &joined{driver: d, scope: sc, ctx: ctx}, nil
}

type joined struct {
	driver *Driver
	scope  uow.Scope
	ctx    context.Context
	done   atomic.Bool
}

func (j *joined) check(ctx context.Context, write bool) error {
	if j.done.Load() {
		return sql.ErrTxDone
	}
	if err := uow.Check(j.ctx, write); err != nil {
		return err
	}
	sc, ok := uow.Current(ctx)
	if !ok || sc.ID() != j.scope.ID() {
		return uow.Fail(j.ctx, uow.ErrScopeMismatch)
	}
	return nil
}

func (j *joined) Exec(c context.Context, q string, a, v any) error {
	if e := j.check(c, true); e != nil {
		return e
	}
	return j.driver.Exec(c, q, a, v)
}

func (j *joined) Query(c context.Context, q string, a, v any) error {
	if e := j.check(c, !readQuery(q)); e != nil {
		return e
	}
	return j.driver.Query(c, q, a, v)
}

func (j *joined) Commit() error {
	if !j.done.CompareAndSwap(false, true) {
		return sql.ErrTxDone
	}
	return uow.Check(j.ctx, false)
}

func (j *joined) Rollback() error {
	if !j.done.CompareAndSwap(false, true) {
		return sql.ErrTxDone
	}
	return j.scope.SetRollbackOnly(uow.ErrRollbackOnly)
}
