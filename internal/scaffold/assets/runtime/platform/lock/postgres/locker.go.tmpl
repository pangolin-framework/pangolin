// Package postgres implements platform/lock.Locker using PostgreSQL session
// advisory locks on dedicated connections with lease TTL enforcement and
// monotonic fencing tokens.
package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pangolin-framework/pangolin/platform/lock"
)

// FencingSource yields a strictly monotonic fencing token for key.
// Applications requiring cross-process monotonicity can pass a DB-backed
// FencingSource (for example via TableFencing).
type FencingSource func(ctx context.Context, conn *sql.Conn, key string) (uint64, error)

// Locker implements lock.Locker over a PostgreSQL *sql.DB pool.
// Each active lease holds a dedicated *sql.Conn for the lifetime of the
// session advisory lock and releases it on Release or TTL expiration.
type Locker struct {
	db      *sql.DB
	prefix  string
	now     func() time.Time
	fencing FencingSource
	seq     atomic.Uint64
}

// Option customizes a PostgreSQL Locker.
type Option func(*Locker)

// WithKeyPrefix namespaces advisory lock hashes so multiple applications
// sharing one database never collide.
func WithKeyPrefix(prefix string) Option {
	return func(l *Locker) { l.prefix = prefix }
}

// WithClock overrides the clock used for TTL enforcement.
func WithClock(now func() time.Time) Option {
	return func(l *Locker) {
		if now != nil {
			l.now = now
		}
	}
}

// WithFencingSource supplies a custom monotonic fencing token generator.
func WithFencingSource(fn FencingSource) Option {
	return func(l *Locker) { l.fencing = fn }
}

// New creates a PostgreSQL advisory lock Locker.
func New(db *sql.DB, opts ...Option) (*Locker, error) {
	if db == nil {
		return nil, lock.ErrInvalid
	}
	l := &Locker{
		db:  db,
		now: time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	return l, nil
}

// AdvisoryKey maps a prefix and lock key deterministically into a signed 64-bit
// PostgreSQL advisory lock identifier using FNV-1a.
func AdvisoryKey(prefix, key string) int64 {
	h := fnv.New64a()
	if prefix != "" {
		_, _ = h.Write([]byte(prefix))
		_, _ = h.Write([]byte{0})
	}
	_, _ = h.Write([]byte(key))
	return int64(h.Sum64())
}

// TableFencing returns a FencingSource backed by a two-column PostgreSQL table
// (lock_key text PRIMARY KEY, fence bigint NOT NULL) that yields strictly
// monotonic cross-instance fencing tokens.
func TableFencing(qualifiedTable string) FencingSource {
	query := fmt.Sprintf(
		"INSERT INTO %s (lock_key, fence) VALUES ($1, 1) ON CONFLICT (lock_key) DO UPDATE SET fence = %s.fence + 1 RETURNING fence",
		qualifiedTable, qualifiedTable,
	)
	return func(ctx context.Context, conn *sql.Conn, key string) (uint64, error) {
		var token int64
		if err := conn.QueryRowContext(ctx, query, key).Scan(&token); err != nil {
			return 0, err
		}
		return uint64(token), nil
	}
}

func (l *Locker) Acquire(ctx context.Context, key string, ttl time.Duration) (lock.Lease, error) {
	if ctx == nil || !lock.ValidKey(key) || ttl <= 0 {
		return nil, lock.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	advKey := AdvisoryKey(l.prefix, key)
	var acquired bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", advKey).Scan(&acquired); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !acquired {
		_ = conn.Close()
		return nil, lock.ErrNotAcquired
	}
	var fence uint64
	if l.fencing != nil {
		fence, err = l.fencing(ctx, conn, key)
		if err != nil {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", advKey)
			_ = conn.Close()
			return nil, err
		}
	} else {
		fence = l.seq.Add(1)
	}
	now := l.now()
	lease := &pgLease{
		locker:  l,
		conn:    conn,
		key:     key,
		advKey:  advKey,
		token:   rand.Text(),
		fence:   fence,
		expires: now.Add(ttl),
	}
	return lease, nil
}

type pgLease struct {
	locker   *Locker
	conn     *sql.Conn
	key      string
	advKey   int64
	token    string
	fence    uint64
	mu       sync.Mutex
	expires  time.Time
	released bool
}

func (l *pgLease) Key() string          { return l.key }
func (l *pgLease) Token() string        { return l.token }
func (l *pgLease) FencingToken() uint64 { return l.fence }
func (l *pgLease) ExpiresAt() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expires
}

func (l *pgLease) Renew(ctx context.Context, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return lock.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released || !l.locker.now().Before(l.expires) {
		l.closeLocked(context.WithoutCancel(ctx))
		return lock.ErrLeaseLost
	}
	var alive int
	if err := l.conn.QueryRowContext(ctx, "SELECT 1").Scan(&alive); err != nil {
		l.closeLocked(context.WithoutCancel(ctx))
		return errors.Join(lock.ErrLeaseLost, err)
	}
	l.expires = l.locker.now().Add(ttl)
	return nil
}

func (l *pgLease) Release(ctx context.Context) error {
	if ctx == nil {
		return lock.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	expired := !l.locker.now().Before(l.expires)
	unlockErr := l.closeLocked(ctx)
	if expired {
		return lock.ErrLeaseLost
	}
	return unlockErr
}

func (l *pgLease) closeLocked(ctx context.Context) error {
	if l.released {
		return nil
	}
	l.released = true
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var unlocked bool
	unlockErr := l.conn.QueryRowContext(cleanupCtx, "SELECT pg_advisory_unlock($1)", l.advKey).Scan(&unlocked)
	closeErr := l.conn.Close()
	if unlockErr != nil {
		return errors.Join(unlockErr, closeErr)
	}
	if !unlocked {
		return errors.Join(lock.ErrLeaseLost, closeErr)
	}
	return closeErr
}

var _ lock.Locker = (*Locker)(nil)
