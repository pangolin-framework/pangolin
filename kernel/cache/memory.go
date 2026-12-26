package cache

import (
	"context"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

type memEntry struct {
	value   []byte
	expires time.Time
}

type flight struct {
	done   chan struct{}
	value  []byte
	err    error
	fenced bool
}

// Memory is a bounded, concurrency-safe in-process Store with earliest-expiry
// eviction, defensive byte copies, singleflight Load coalescing, write/delete
// fencing, and injectable clock.Clock support. It starts zero background goroutines.
type Memory struct {
	mu       sync.Mutex
	capacity int
	clock    clock.Clock
	entries  map[string]memEntry
	flights  map[string]*flight
	stats    Stats
}

var (
	_ Store            = (*Memory)(nil)
	_ BackendDescriber = (*Memory)(nil)
)

// NewMemory creates a bounded in-memory Store using clk for TTL checks.
func NewMemory(capacity int, clk clock.Clock) (*Memory, error) {
	if capacity < 1 {
		return nil, ErrInvalid
	}
	return &Memory{
		capacity: capacity,
		clock:    clock.Effective(clk),
		entries:  make(map[string]memEntry),
		flights:  make(map[string]*flight),
	}, nil
}

// Backend implements BackendDescriber.
func (*Memory) Backend() string { return "memory" }

func (m *Memory) now() time.Time { return clock.Effective(m.clock).Now().UTC() }

// SetClock overrides the clock used for TTL expiry checks on m.
func (m *Memory) SetClock(clk clock.Clock) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.clock = clock.Effective(clk)
	m.mu.Unlock()
}

// Stats returns a snapshot of cache counters.
func (m *Memory) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

func (m *Memory) putLocked(encoded string, value []byte, ttl time.Duration) {
	if _, ok := m.entries[encoded]; !ok && len(m.entries) >= m.capacity {
		var victim string
		var earliest time.Time
		for key, e := range m.entries {
			if victim == "" || e.expires.Before(earliest) {
				victim, earliest = key, e.expires
			}
		}
		delete(m.entries, victim)
		m.stats.Evictions++
	}
	m.entries[encoded] = memEntry{
		value:   append([]byte(nil), value...),
		expires: m.now().Add(ttl),
	}
}

func (m *Memory) Get(ctx context.Context, k Key) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, ErrInvalid
	}
	encoded, err := Encode("", k)
	if err != nil {
		return nil, false, err
	}
	if err = ctx.Err(); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[encoded]
	if ok && m.now().Before(e.expires) {
		m.stats.Hits++
		return append([]byte(nil), e.value...), true, nil
	}
	if ok {
		delete(m.entries, encoded)
	}
	m.stats.Misses++
	return nil, false, nil
}

func (m *Memory) Set(ctx context.Context, k Key, value []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	encoded, err := Encode("", k)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if f := m.flights[encoded]; f != nil {
		f.fenced = true
	}
	m.putLocked(encoded, value, ttl)
	return nil
}

func (m *Memory) Delete(ctx context.Context, k Key) error {
	return m.DeleteMany(ctx, k)
}

func (m *Memory) DeleteMany(ctx context.Context, keys ...Key) error {
	if ctx == nil {
		return ErrInvalid
	}
	if len(keys) == 0 {
		return ctx.Err()
	}
	encoded := make([]string, len(keys))
	for i, k := range keys {
		ek, err := Encode("", k)
		if err != nil {
			return err
		}
		encoded[i] = ek
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ek := range encoded {
		if f := m.flights[ek]; f != nil {
			f.fenced = true
		}
		delete(m.entries, ek)
		m.stats.Invalidations++
	}
	return nil
}

func (m *Memory) GetMany(ctx context.Context, keys []Key) (map[Key][]byte, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return map[Key][]byte{}, nil
	}
	encoded := make([]string, len(keys))
	for i, k := range keys {
		ek, err := Encode("", k)
		if err != nil {
			return nil, err
		}
		encoded[i] = ek
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	out := make(map[Key][]byte, len(keys))
	for i, ek := range encoded {
		e, ok := m.entries[ek]
		if ok && now.Before(e.expires) {
			m.stats.Hits++
			out[keys[i]] = append([]byte(nil), e.value...)
			continue
		}
		if ok {
			delete(m.entries, ek)
		}
		m.stats.Misses++
	}
	return out, nil
}

func (m *Memory) SetMany(ctx context.Context, items []Item, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	encoded := make([]string, len(items))
	for i, it := range items {
		ek, err := Encode("", it.Key)
		if err != nil {
			return err
		}
		encoded[i] = ek
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, ek := range encoded {
		if f := m.flights[ek]; f != nil {
			f.fenced = true
		}
		m.putLocked(ek, items[i].Value, ttl)
	}
	return nil
}

// Load coalesces concurrent misses for k. Waiters can cancel independently;
// failed or canceled loaders never fill the cache; Set/SetMany/Delete/DeleteMany
// fence in-flight loaders against writing stale values; panics release waiters
// before re-panicking.
func (m *Memory) Load(ctx context.Context, k Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, ErrInvalid
	}
	encoded, err := Encode("", k)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if e, ok := m.entries[encoded]; ok && m.now().Before(e.expires) {
		m.stats.Hits++
		cp := append([]byte(nil), e.value...)
		m.mu.Unlock()
		return cp, nil
	}
	if f := m.flights[encoded]; f != nil && !f.fenced {
		m.stats.Coalesced++
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return append([]byte(nil), f.value...), f.err
		}
	}
	m.stats.Misses++
	f := &flight{done: make(chan struct{})}
	m.flights[encoded] = f
	m.stats.Loads++
	m.mu.Unlock()

	defer func() {
		if p := recover(); p != nil {
			m.finishFlight(encoded, f, nil, ErrInvalid, ttl)
			panic(p)
		}
	}()

	value, err := load(ctx)
	if err == nil {
		err = ctx.Err()
	}
	m.finishFlight(encoded, f, value, err, ttl)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), value...), nil
}

func (m *Memory) finishFlight(encoded string, f *flight, value []byte, err error, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		f.value = append([]byte(nil), value...)
	}
	f.err = err
	if err == nil && !f.fenced {
		m.putLocked(encoded, value, ttl)
	}
	if m.flights[encoded] == f {
		delete(m.flights, encoded)
	}
	close(f.done)
}
