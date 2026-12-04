// Package lock defines a backend-neutral distributed lock port with lease
// renewal and monotonic fencing tokens, plus an in-process memory locker.
package lock

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalid indicates invalid lock arguments (empty key, non-positive TTL, nil locker).
	ErrInvalid = errors.New("LOCK_INVALID")
	// ErrNotAcquired indicates the lock is currently held by another owner.
	ErrNotAcquired = errors.New("LOCK_NOT_ACQUIRED")
	// ErrLeaseLost indicates the lease expired or is no longer owned by this holder.
	ErrLeaseLost = errors.New("LOCK_LEASE_LOST")
)

// Lease represents an actively held distributed lock.
// Callers must pass FencingToken to downstream resources when protecting
// against stale writes after GC pauses or network partitions.
type Lease interface {
	Key() string
	Token() string
	FencingToken() uint64
	ExpiresAt() time.Time
	Renew(ctx context.Context, ttl time.Duration) error
	Release(ctx context.Context) error
}

// Locker acquires exclusive distributed locks with bounded TTLs.
type Locker interface {
	Acquire(ctx context.Context, key string, ttl time.Duration) (Lease, error)
}

// WaitConfig controls AcquireWait polling behavior.
type WaitConfig struct {
	InitialInterval time.Duration
	MaxInterval     time.Duration
}

// WaitOption customizes AcquireWait.
type WaitOption func(*WaitConfig)

// WithRetryInterval sets the initial polling interval for AcquireWait.
func WithRetryInterval(d time.Duration) WaitOption {
	return func(c *WaitConfig) {
		if d > 0 {
			c.InitialInterval = d
		}
	}
}

// WithMaxRetryInterval sets the maximum backoff interval for AcquireWait.
func WithMaxRetryInterval(d time.Duration) WaitOption {
	return func(c *WaitConfig) {
		if d > 0 {
			c.MaxInterval = d
		}
	}
}

// AcquireWait repeatedly attempts Acquire with bounded exponential backoff
// until the lock is acquired or ctx expires.
func AcquireWait(ctx context.Context, locker Locker, key string, ttl time.Duration, opts ...WaitOption) (Lease, error) {
	if ctx == nil || locker == nil || !ValidKey(key) || ttl <= 0 {
		return nil, ErrInvalid
	}
	cfg := WaitConfig{
		InitialInterval: 10 * time.Millisecond,
		MaxInterval:     250 * time.Millisecond,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.MaxInterval < cfg.InitialInterval {
		cfg.MaxInterval = cfg.InitialInterval
	}
	wait := cfg.InitialInterval
	for {
		lease, err := locker.Acquire(ctx, key, ttl)
		if err == nil {
			return lease, nil
		}
		if !errors.Is(err, ErrNotAcquired) {
			return nil, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		wait *= 2
		if wait > cfg.MaxInterval {
			wait = cfg.MaxInterval
		}
	}
}

// StartAutoRenew spawns a background goroutine that renews lease every
// interval until stop is called, ctx is canceled, or Renew returns an error.
// Any renewal error is delivered on the buffered lost channel and stops renewal.
func StartAutoRenew(ctx context.Context, lease Lease, ttl, interval time.Duration) (stop func(), lost <-chan error) {
	errCh := make(chan error, 1)
	if ctx == nil || lease == nil || ttl <= 0 || interval <= 0 || interval >= ttl {
		errCh <- ErrInvalid
		close(errCh)
		return func() {}, errCh
	}
	done := make(chan struct{})
	var once sync.Once
	stop = func() {
		once.Do(func() { close(done) })
	}
	go func() {
		defer close(errCh)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewCtx, cancel := context.WithTimeout(ctx, ttl/2)
				err := lease.Renew(renewCtx, ttl)
				cancel()
				if err != nil {
					errCh <- err
					return
				}
			}
		}
	}()
	return stop, errCh
}

// ValidKey checks that a lock key is non-empty and free of surrounding whitespace.
func ValidKey(key string) bool {
	return key != "" && strings.TrimSpace(key) == key
}

type memEntry struct {
	token   string
	fence   uint64
	expires time.Time
}

// Memory is an in-process Locker with monotonic per-key fencing tokens.
type Memory struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[string]memEntry
	fences  map[string]uint64
}

// MemoryOption configures Memory.
type MemoryOption func(*Memory)

// WithClock overrides the clock used for TTL checks.
func WithClock(now func() time.Time) MemoryOption {
	return func(m *Memory) {
		if now != nil {
			m.now = now
		}
	}
}

// NewMemory creates an in-process Locker.
func NewMemory(opts ...MemoryOption) *Memory {
	m := &Memory{
		now:     time.Now,
		entries: make(map[string]memEntry),
		fences:  make(map[string]uint64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

func (m *Memory) Acquire(ctx context.Context, key string, ttl time.Duration) (Lease, error) {
	if ctx == nil || !ValidKey(key) || ttl <= 0 {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if cur, ok := m.entries[key]; ok && now.Before(cur.expires) {
		return nil, ErrNotAcquired
	}
	m.fences[key]++
	fence := m.fences[key]
	tok := rand.Text()
	exp := now.Add(ttl)
	m.entries[key] = memEntry{token: tok, fence: fence, expires: exp}
	return &memLease{
		locker:  m,
		key:     key,
		token:   tok,
		fence:   fence,
		expires: exp,
	}, nil
}

type memLease struct {
	locker   *Memory
	key      string
	token    string
	fence    uint64
	mu       sync.Mutex
	expires  time.Time
	released bool
}

func (l *memLease) Key() string          { return l.key }
func (l *memLease) Token() string        { return l.token }
func (l *memLease) FencingToken() uint64 { return l.fence }
func (l *memLease) ExpiresAt() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expires
}

func (l *memLease) Renew(ctx context.Context, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.locker.mu.Lock()
	defer l.locker.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return ErrLeaseLost
	}
	now := l.locker.now()
	cur, ok := l.locker.entries[l.key]
	if !ok || cur.token != l.token || !now.Before(cur.expires) {
		return ErrLeaseLost
	}
	next := now.Add(ttl)
	cur.expires = next
	l.locker.entries[l.key] = cur
	l.expires = next
	return nil
}

func (l *memLease) Release(ctx context.Context) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.locker.mu.Lock()
	defer l.locker.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	l.released = true
	now := l.locker.now()
	cur, ok := l.locker.entries[l.key]
	if !ok || cur.token != l.token || !now.Before(cur.expires) {
		return ErrLeaseLost
	}
	delete(l.locker.entries, l.key)
	return nil
}

var _ Locker = (*Memory)(nil)
