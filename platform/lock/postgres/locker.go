// Package postgres implements platform/lock.Locker using PostgreSQL session
// advisory locks on dedicated connections with lease TTL enforcement and
// monotonic fencing tokens.
package postgres

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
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
	clock   clock.TimerClock
	fencing FencingSource
	seq     atomic.Uint64
}

func (l *Locker) now() time.Time { return clock.EffectiveTimer(l.clock).Now().UTC() }

// Option customizes a PostgreSQL Locker.
type Option func(*Locker)

// WithKeyPrefix namespaces advisory lock hashes so multiple applications
// sharing one database never collide.
func WithKeyPrefix(prefix string) Option {
	return func(l *Locker) { l.prefix = prefix }
}

// WithClock overrides the clock/timer used for TTL enforcement.
func WithClock(c clock.Clock) Option {
	return func(l *Locker) {
		if c != nil {
			l.clock = clock.EffectiveTimer(c)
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
		db: db,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}
	l.clock = clock.EffectiveTimer(l.clock)
	return l, nil
}

// AdvisoryKey maps a prefix and lock key deterministically into a signed 64-bit
// PostgreSQL advisory lock identifier using length-prefixed SHA-256.
func AdvisoryKey(prefix, key string) int64 {
	h := sha256.New()
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(prefix)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(prefix))
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(key)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(key))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

func validSQLIdentPart(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
				return false
			}
		}
	}
	return true
}

func validQualifiedTable(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 1 && len(parts) != 2 {
		return false
	}
	for _, p := range parts {
		if !validSQLIdentPart(p) {
			return false
		}
	}
	return true
}

// TableFencing returns a FencingSource backed by a two-column PostgreSQL table
// (lock_key text PRIMARY KEY, fence bigint NOT NULL) that yields strictly
// monotonic cross-instance fencing tokens.
func TableFencing(qualifiedTable string) FencingSource {
	if !validQualifiedTable(qualifiedTable) {
		return func(context.Context, *sql.Conn, string) (uint64, error) {
			return 0, lock.ErrInvalid
		}
	}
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
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			var unlocked bool
			uerr := conn.QueryRowContext(cleanupCtx, "SELECT pg_advisory_unlock($1)", advKey).Scan(&unlocked)
			cancel()
			if uerr != nil || !unlocked {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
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
	lease.mu.Lock()
	lease.armTimerLocked(ttl)
	lease.mu.Unlock()
	return lease, nil
}

type pgLease struct {
	locker         *Locker
	conn           *sql.Conn
	key            string
	advKey         int64
	token          string
	fence          uint64
	mu             sync.Mutex
	expires        time.Time
	timer          clock.Timer
	timerGen       uint64
	closed         bool
	expiredByTimer bool
}

func (l *pgLease) armTimerLocked(ttl time.Duration) {
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timerGen++
	gen := l.timerGen
	l.timer = l.locker.clock.AfterFunc(ttl, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.closed || l.timerGen != gen {
			return
		}
		l.expiredByTimer = true
		_ = l.closeLocked(context.Background())
	})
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
	if l.closed || !l.locker.now().Before(l.expires) {
		_ = l.closeLocked(context.WithoutCancel(ctx))
		return lock.ErrLeaseLost
	}
	var alive int
	if err := l.conn.QueryRowContext(ctx, "SELECT 1").Scan(&alive); err != nil {
		_ = l.closeLocked(context.WithoutCancel(ctx))
		return errors.Join(lock.ErrLeaseLost, err)
	}
	l.expires = l.locker.now().Add(ttl)
	l.armTimerLocked(ttl)
	return nil
}

func (l *pgLease) Release(ctx context.Context) error {
	if ctx == nil {
		return lock.ErrInvalid
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		if l.expiredByTimer {
			l.expiredByTimer = false
			return lock.ErrLeaseLost
		}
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
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.closed {
		return nil
	}
	l.closed = true
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var unlocked bool
	unlockErr := l.conn.QueryRowContext(cleanupCtx, "SELECT pg_advisory_unlock($1)", l.advKey).Scan(&unlocked)
	if unlockErr != nil || !unlocked {
		_ = l.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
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
