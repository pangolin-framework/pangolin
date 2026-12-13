package ucharness

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
)

// Observer reads database state on an independent connection outside any tested UOW.
type Observer struct {
	db      *sql.DB
	dialect database.Dialect
}

// NewObserver wraps an independent *sql.DB connection for post-operation verification.
func NewObserver(db *sql.DB, dialect database.Dialect) *Observer {
	return &Observer{db: db, dialect: dialect}
}

// Table returns the engine-qualified table name via Dialect.Table.
func (o *Observer) Table(schema, table string) string {
	return o.dialect.Table(schema, table)
}

// Count returns the number of rows matching where (empty where counts all rows).
func (o *Observer) Count(t *testing.T, tableExpr string, where string, args ...any) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q := "SELECT COUNT(*) FROM " + tableExpr
	if where != "" {
		q += " WHERE " + where
	}
	var count int64
	if err := o.db.QueryRowContext(ctx, q, args...).Scan(&count); err != nil {
		t.Fatalf("Observer.Count(%s): %v", q, err)
	}
	return count
}

// Row executes a single-row read query outside any tested UOW.
func (o *Observer) Row(query string, args ...any) database.Row {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	return observedRow{row: o.db.QueryRowContext(ctx, query, args...), cancel: cancel}
}

type observedRow struct {
	row    *sql.Row
	cancel context.CancelFunc
}

func (r observedRow) Scan(dest ...any) error {
	defer r.cancel()
	return r.row.Scan(dest...)
}

// Rows executes a multi-row read query outside any tested UOW.
func (o *Observer) Rows(t *testing.T, query string, args ...any) *sql.Rows {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	rows, err := o.db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("Observer.Rows(%s): %v", query, err)
	}
	return rows
}

// Exists reports whether at least one row matches where.
func (o *Observer) Exists(t *testing.T, tableExpr string, where string, args ...any) bool {
	t.Helper()
	return o.Count(t, tableExpr, where, args...) > 0
}

// Exec executes an arbitrary setup or tamper SQL statement on the independent DB connection.
func (o *Observer) Exec(t *testing.T, query string, args ...any) sql.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := o.db.ExecContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("Observer.Exec(%s): %v", query, err)
	}
	return res
}

// Placeholder formats the 1-based SQL parameter marker for the engine.
func (o *Observer) Placeholder(n int) string {
	return o.dialect.Placeholder(n)
}

// StringVal scans a single string column for a matching row.
func (o *Observer) StringVal(t *testing.T, query string, args ...any) (string, bool) {
	t.Helper()
	var v string
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := o.db.QueryRowContext(ctx, query, args...).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false
	}
	if err != nil {
		t.Fatalf("Observer.StringVal(%s): %v", query, err)
	}
	return v, true
}

// DebugRows returns a formatted dump of rows for diagnostic failure messages.
func (o *Observer) DebugRows(query string, args ...any) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := o.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Sprintf("query error: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return fmt.Sprintf("columns error: %v", err)
	}
	out := fmt.Sprintf("cols=%v\n", cols)
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err == nil {
			out += fmt.Sprintf("  %v\n", vals)
		} else {
			return out + fmt.Sprintf("scan error: %v", err)
		}
	}
	if err := rows.Err(); err != nil {
		return out + fmt.Sprintf("rows error: %v", err)
	}
	return out
}
