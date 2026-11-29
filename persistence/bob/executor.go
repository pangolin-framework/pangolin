// Package bob provides an optional, thin integration adapter between
// github.com/stephenafamo/bob and panGOlin's persistence/uow,
// persistence/database, and persistence/datafilter packages.
//
// It lives in its own Go sub-module so core panGOlin stays dependency-minimal.
// All SQL execution routes through database.Current(ctx) — never a raw pool or
// unmanaged transaction — and write hooks enforce uow.Check(ctx, true) before
// SQL is sent (closing the SQLite read-only write-intent gap).
package bob

import (
	"context"
	"database/sql"
	"errors"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/stephenafamo/bob"
	"github.com/stephenafamo/scan"
)

// ErrColumnsUnsupported reports a database.Rows implementation that does not
// expose Columns() ([]string, error) for bob/scan struct mapping.
var ErrColumnsUnsupported = errors.New("BOB_ROWS_COLUMNS_UNSUPPORTED")

// writeQueryIntentVar marks a context as executing a write-returning query
// (for example INSERT/UPDATE/DELETE ... RETURNING) so Executor.QueryContext
// routes through database.Executor.QueryWrite instead of read Query.
var writeQueryIntentVar = ambient.New[bool]()

// WithWriteQueryIntent marks ctx so Executor.QueryContext routes through
// database.Executor.QueryWrite (enforcing ReadWrite UOW before sending SQL).
func WithWriteQueryIntent(ctx context.Context) context.Context {
	return writeQueryIntentVar.With(ctx, true)
}

// Executor implements bob.Executor by delegating every operation to
// database.Current(ctx). It holds no connection or transaction state and is
// safe to share as a singleton across goroutines.
type Executor struct{}

var _ bob.Executor = Executor{}

// ExecContext executes a write statement through database.Current(ctx).Exec,
// which enforces an active ReadWrite UOW before sending SQL.
func (Executor) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	exec, err := database.Current(ctx)
	if err != nil {
		return nil, err
	}
	res, err := exec.Exec(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return execResultAdapter{res: res}, nil
}

// QueryContext executes a query through database.Current(ctx). When
// WithWriteQueryIntent(ctx) is set (e.g. by write hooks for RETURNING queries),
// it routes through QueryWrite so ReadOnly UOWs fail closed even on SQLite.
func (Executor) QueryContext(ctx context.Context, query string, args ...any) (scan.Rows, error) {
	exec, err := database.Current(ctx)
	if err != nil {
		return nil, err
	}
	var rows database.Rows
	if writeIntent, ok := writeQueryIntentVar.Current(ctx); ok && writeIntent {
		rows, err = exec.QueryWrite(ctx, query, args...)
	} else {
		rows, err = exec.Query(ctx, query, args...)
	}
	if err != nil {
		return nil, err
	}
	return rowsAdapter{rows: rows}, nil
}

type execResultAdapter struct {
	res database.ExecResult
}

func (a execResultAdapter) LastInsertId() (int64, error) { return a.res.LastInsertID, nil }
func (a execResultAdapter) RowsAffected() (int64, error) { return a.res.RowsAffected, nil }

type columnRows interface {
	Columns() ([]string, error)
}

type rowsAdapter struct {
	rows database.Rows
}

func (r rowsAdapter) Close() error {
	r.rows.Close()
	return nil
}

func (r rowsAdapter) Columns() ([]string, error) {
	if cr, ok := r.rows.(columnRows); ok {
		return cr.Columns()
	}
	return nil, ErrColumnsUnsupported
}

func (r rowsAdapter) Next() bool             { return r.rows.Next() }
func (r rowsAdapter) Scan(dest ...any) error { return r.rows.Scan(dest...) }
func (r rowsAdapter) Err() error             { return r.rows.Err() }
