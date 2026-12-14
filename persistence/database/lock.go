package database

import (
	"context"
	"fmt"
)

// RowLock selects a row-locking strategy for a SELECT executed inside a
// ReadWrite unit of work.
//
// Engine semantics are reported truthfully, never emulated:
//   - PostgreSQL and MySQL 8+ append FOR UPDATE / FOR SHARE, optionally with
//     NOWAIT or SKIP LOCKED.
//   - SQLite has no row locks. RowLockUpdate and RowLockShare render no
//     clause and rely on the ReadWrite transaction serialization of
//     persistence/sqlite (single writer). NOWAIT and SKIP LOCKED fail closed
//     with ErrCapabilityRequired instead of silently blocking.
//
// A locked SELECT MUST run through Executor.QueryWrite/QueryRowWrite (or the
// QuerySpec/EntitySelect Query helpers, which route there automatically) so a
// ReadOnly unit of work is rejected on every engine, including SQLite where no
// clause would otherwise reveal the intent.
type RowLock uint8

const (
	RowLockNone RowLock = iota
	RowLockUpdate
	RowLockShare
	RowLockUpdateNoWait
	RowLockShareNoWait
	RowLockUpdateSkipLocked
	RowLockShareSkipLocked
)

// Valid reports whether l is a known strategy.
func (l RowLock) Valid() bool { return l <= RowLockShareSkipLocked }

// RowLockClause renders the engine row-locking clause for lock, including a
// leading space when non-empty.
func (d Dialect) RowLockClause(lock RowLock) (string, error) {
	if !lock.Valid() {
		return "", fmt.Errorf("%w: unknown row lock %d", ErrInvalidQuerySpec, lock)
	}
	if lock == RowLockNone {
		return "", nil
	}
	eff := d.Effective()
	switch eff.Engine {
	case EnginePostgres, EngineMySQL:
		return map[RowLock]string{
			RowLockUpdate:           " FOR UPDATE",
			RowLockShare:            " FOR SHARE",
			RowLockUpdateNoWait:     " FOR UPDATE NOWAIT",
			RowLockShareNoWait:      " FOR SHARE NOWAIT",
			RowLockUpdateSkipLocked: " FOR UPDATE SKIP LOCKED",
			RowLockShareSkipLocked:  " FOR SHARE SKIP LOCKED",
		}[lock], nil
	case EngineSQLite:
		if lock == RowLockUpdate || lock == RowLockShare {
			return "", nil
		}
		return "", fmt.Errorf("%w: backend sqlite lacks row-lock-wait-options", ErrCapabilityRequired)
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedEngine, eff.Engine)
	}
}

// Query builds the SELECT and runs it on the current unit of work. When Lock
// is set it runs through QueryWrite, so the unit of work must be ReadWrite.
// The caller owns closing the returned Rows.
func (q QuerySpec) Query(ctx context.Context, d Dialect) (Rows, error) {
	query, args, err := q.BuildSelect(ctx, d)
	if err != nil {
		return nil, err
	}
	ex, err := Current(ctx)
	if err != nil {
		return nil, err
	}
	if q.Lock != RowLockNone {
		return ex.QueryWrite(ctx, query, args...)
	}
	return ex.Query(ctx, query, args...)
}

// QueryRow builds the SELECT and runs it as a single-row statement on the
// current unit of work, through QueryRowWrite when Lock is set.
func (q QuerySpec) QueryRow(ctx context.Context, d Dialect) Row {
	query, args, err := q.BuildSelect(ctx, d)
	if err != nil {
		return failedRow{err}
	}
	ex, err := Current(ctx)
	if err != nil {
		return failedRow{err}
	}
	if q.Lock != RowLockNone {
		return ex.QueryRowWrite(ctx, query, args...)
	}
	return ex.QueryRow(ctx, query, args...)
}
