package cache

import (
	"bytes"
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

// WindowCounter reports the post-increment count and remaining TTL of an atomic
// window counter key.
type WindowCounter struct {
	Count        int64
	RemainingTTL time.Duration
}

// EphemeralStore provides atomic short-lived state primitives shared by
// authentication flows (login challenges, device registrations, replay nonces)
// and throttling counters. MemoryEphemeral and Redis Lua backends implement the
// exact same contract.
type EphemeralStore interface {
	// SetNX atomically stores value with ttl only if key does not exist or has expired.
	SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error)
	// Get retrieves the current non-expired value for key.
	Get(ctx context.Context, key string) ([]byte, bool, error)
	// GetAndDelete atomically retrieves and deletes key (single-use consume).
	GetAndDelete(ctx context.Context, key string) ([]byte, bool, error)
	// CompareAndSwap atomically replaces expected with next and resets ttl.
	CompareAndSwap(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error)
	// Delete removes key immediately.
	Delete(ctx context.Context, key string) error
	// IncrementWindow atomically adds delta to an integer counter key. If the key
	// does not exist or has expired, it starts at delta with TTL set to window.
	IncrementWindow(ctx context.Context, key string, delta int64, window time.Duration) (WindowCounter, error)
}

type ephemeralEntry struct {
	value   []byte
	counter int64
	isInt   bool
	expires time.Time
}

// MemoryEphemeral is a thread-safe, bounded in-process EphemeralStore suitable
// for single-instance deployments and tests.
type MemoryEphemeral struct {
	mu       sync.Mutex
	capacity int
	clock    clock.Clock
	entries  map[string]ephemeralEntry
}

func (m *MemoryEphemeral) now() time.Time { return clock.Effective(m.clock).Now().UTC() }

// MemoryEphemeralOption configures MemoryEphemeral.
type MemoryEphemeralOption func(*MemoryEphemeral)

// WithEphemeralClock overrides the clock for deterministic testing.
func WithEphemeralClock(c clock.Clock) MemoryEphemeralOption {
	return func(m *MemoryEphemeral) {
		if c != nil {
			m.clock = c
		}
	}
}

// NewMemoryEphemeral creates a bounded in-memory EphemeralStore.
func NewMemoryEphemeral(capacity int, opts ...MemoryEphemeralOption) (*MemoryEphemeral, error) {
	if capacity < 1 {
		return nil, ErrInvalid
	}
	m := &MemoryEphemeral{
		capacity: capacity,
		entries:  make(map[string]ephemeralEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	m.clock = clock.Effective(m.clock)
	return m, nil
}

func validEphemeralKey(key string) bool {
	return key != "" && strings.TrimSpace(key) == key
}

func (m *MemoryEphemeral) evictLocked(now time.Time) {
	for k, e := range m.entries {
		if !now.Before(e.expires) {
			delete(m.entries, k)
		}
	}
	if len(m.entries) < m.capacity {
		return
	}
	var victim string
	var earliest time.Time
	for k, e := range m.entries {
		if victim == "" || e.expires.Before(earliest) {
			victim, earliest = k, e.expires
		}
	}
	if victim != "" {
		delete(m.entries, victim)
	}
}

func (m *MemoryEphemeral) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if ctx == nil || !validEphemeralKey(key) || ttl <= 0 {
		return false, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if e, ok := m.entries[key]; ok && now.Before(e.expires) {
		return false, nil
	}
	m.evictLocked(now)
	m.entries[key] = ephemeralEntry{
		value:   append([]byte(nil), value...),
		expires: now.Add(ttl),
	}
	return true, nil
}

func (m *MemoryEphemeral) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if ctx == nil || !validEphemeralKey(key) {
		return nil, false, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e, ok := m.entries[key]
	if !ok || !now.Before(e.expires) || e.isInt {
		if ok && !now.Before(e.expires) {
			delete(m.entries, key)
		}
		return nil, false, nil
	}
	return append([]byte(nil), e.value...), true, nil
}

func (m *MemoryEphemeral) GetAndDelete(ctx context.Context, key string) ([]byte, bool, error) {
	if ctx == nil || !validEphemeralKey(key) {
		return nil, false, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e, ok := m.entries[key]
	if !ok {
		return nil, false, nil
	}
	if !now.Before(e.expires) {
		delete(m.entries, key)
		return nil, false, nil
	}
	if e.isInt {
		return nil, false, nil
	}
	delete(m.entries, key)
	return append([]byte(nil), e.value...), true, nil
}

func (m *MemoryEphemeral) CompareAndSwap(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	if ctx == nil || !validEphemeralKey(key) || ttl <= 0 {
		return false, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e, ok := m.entries[key]
	if !ok || !now.Before(e.expires) || e.isInt {
		if ok && !now.Before(e.expires) {
			delete(m.entries, key)
		}
		return false, nil
	}
	if !bytes.Equal(e.value, expected) {
		return false, nil
	}
	m.entries[key] = ephemeralEntry{
		value:   append([]byte(nil), next...),
		expires: now.Add(ttl),
	}
	return true, nil
}

func (m *MemoryEphemeral) Delete(ctx context.Context, key string) error {
	if ctx == nil || !validEphemeralKey(key) {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, key)
	return nil
}

func (m *MemoryEphemeral) IncrementWindow(ctx context.Context, key string, delta int64, window time.Duration) (WindowCounter, error) {
	if ctx == nil || !validEphemeralKey(key) || delta <= 0 || window <= 0 {
		return WindowCounter{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return WindowCounter{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e, ok := m.entries[key]
	if ok && now.Before(e.expires) {
		if !e.isInt {
			return WindowCounter{}, ErrInvalid
		}
		if delta > math.MaxInt64-e.counter {
			return WindowCounter{}, ErrInvalid
		}
		e.counter += delta
		m.entries[key] = e
		return WindowCounter{Count: e.counter, RemainingTTL: e.expires.Sub(now)}, nil
	}
	m.evictLocked(now)
	m.entries[key] = ephemeralEntry{
		counter: delta,
		isInt:   true,
		expires: now.Add(window),
	}
	return WindowCounter{Count: delta, RemainingTTL: window}, nil
}

var _ EphemeralStore = (*MemoryEphemeral)(nil)
