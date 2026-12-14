package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/binary"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// AdvisoryXactKey maps (namespace, key) deterministically into a signed
// 64-bit PostgreSQL advisory lock identifier using length-prefixed SHA-256, so
// ("a","bc") and ("ab","c") never collide. It matches
// platform/lock/postgres.AdvisoryKey for the same (prefix, key).
func AdvisoryXactKey(namespace, key string) int64 {
	h := sha256.New()
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(namespace)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(namespace))
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(key)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(key))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

// AdvisoryXactLock blocks until it acquires a transaction-scoped advisory lock
// (pg_advisory_xact_lock) inside the active ReadWrite unit of work. The lock is
// released by the engine on COMMIT or ROLLBACK, never by the caller, so it can
// neither leak into the pool nor outlive the transaction. Waiting honors the
// unit-of-work context deadline.
func AdvisoryXactLock(ctx context.Context, namespace, key string) error {
	ex, lockID, err := advisoryExecutor(ctx, namespace, key)
	if err != nil {
		return err
	}
	_, err = ex.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockID)
	return err
}

// TryAdvisoryXactLock attempts a transaction-scoped advisory lock
// (pg_try_advisory_xact_lock) without waiting and reports whether it was
// acquired. An acquired lock is released on COMMIT or ROLLBACK.
func TryAdvisoryXactLock(ctx context.Context, namespace, key string) (bool, error) {
	ex, lockID, err := advisoryExecutor(ctx, namespace, key)
	if err != nil {
		return false, err
	}
	var acquired bool
	if err := ex.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", lockID).Scan(&acquired); err != nil {
		return false, err
	}
	return acquired, nil
}

func advisoryExecutor(ctx context.Context, namespace, key string) (*Executor, int64, error) {
	if ctx == nil || namespace == "" || key == "" {
		return nil, 0, uow.ErrOptionsInvalid
	}
	ex, err := Current(ctx, true)
	if err != nil {
		return nil, 0, err
	}
	return ex, AdvisoryXactKey(namespace, key), nil
}
