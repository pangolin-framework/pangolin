package cache

import (
	"container/heap"
	"context"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

type memEntry struct {
	key     string
	value   []byte
	expires time.Time
	heapIdx int
}

type expiryHeap []*memEntry

func (h expiryHeap) Len() int           { return len(h) }
func (h expiryHeap) Less(i, j int) bool { return h[i].expires.Before(h[j].expires) }
func (h expiryHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIdx = i
	h[j].heapIdx = j
}
func (h *expiryHeap) Push(x any) {
	e := x.(*memEntry)
	e.heapIdx = len(*h)
	*h = append(*h, e)
}
func (h *expiryHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	old[n-1] = nil
	e.heapIdx = -1
	*h = old[:n-1]
	return e
}

type flight struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	value    []byte
	err      error
	panicked bool
	panicVal any
	fenced   bool
}

// Memory is a bounded, concurrency-safe in-process Store with O(log N)
// min-heap earliest-expiry eviction, defensive byte copies, ref-counted
// singleflight Load coalescing (leader cancellation never poisons live
// waiters), write/delete fencing, SetNX support, KeyPrefix isolation, and
// injectable clock.Clock support. It starts zero persistent background
// sweeper goroutines (Load spawns a short-lived per-flight goroutine
// decoupled from leader cancellation).
type Memory struct {
	mu       sync.Mutex
	capacity int
	prefix   string
	clock    clock.Clock
	entries  map[string]*memEntry
	expHeap  expiryHeap
	flights  map[string]*flight
	stats    Stats
}

var (
	_ Store            = (*Memory)(nil)
	_ SetNXStore       = (*Memory)(nil)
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
		entries:  make(map[string]*memEntry),
		flights:  make(map[string]*flight),
	}, nil
}

// NewMemoryWithOptions creates a bounded Memory Store honoring normalized
// opts.KeyPrefix and opts.MemoryCapacity.
func NewMemoryWithOptions(opts Options, clk clock.Clock) (*Memory, error) {
	norm, err := opts.Normalize()
	if err != nil {
		return nil, err
	}
	m, err := NewMemory(norm.MemoryCapacity, clk)
	if err != nil {
		return nil, err
	}
	m.prefix = norm.KeyPrefix
	return m, nil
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

// SetKeyPrefix configures the key prefix applied when encoding keys on m.
func (m *Memory) SetKeyPrefix(prefix string) error {
	if m == nil {
		return ErrInvalid
	}
	if prefix != "" {
		if err := validateSegment(prefix); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.prefix = prefix
	m.mu.Unlock()
	return nil
}

// Stats returns a snapshot of cache counters.
func (m *Memory) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

func (m *Memory) encodeKey(k Key) (string, error) {
	m.mu.Lock()
	prefix := m.prefix
	m.mu.Unlock()
	return Encode(prefix, k)
}

func (m *Memory) deleteLocked(encoded string) bool {
	e, ok := m.entries[encoded]
	if !ok {
		return false
	}
	delete(m.entries, encoded)
	if e.heapIdx >= 0 {
		heap.Remove(&m.expHeap, e.heapIdx)
	}
	return true
}

func (m *Memory) putLocked(encoded string, value []byte, ttl time.Duration, now time.Time) {
	if existing, ok := m.entries[encoded]; ok {
		existing.value = append([]byte(nil), value...)
		existing.expires = now.Add(ttl)
		heap.Fix(&m.expHeap, existing.heapIdx)
		return
	}
	// First reclaim any already-expired roots in O(log N) without counting as eviction.
	for len(m.expHeap) > 0 && !now.Before(m.expHeap[0].expires) {
		expired := heap.Pop(&m.expHeap).(*memEntry)
		delete(m.entries, expired.key)
	}
	if len(m.entries) >= m.capacity && len(m.expHeap) > 0 {
		victim := heap.Pop(&m.expHeap).(*memEntry)
		delete(m.entries, victim.key)
		m.stats.Evictions++
	}
	e := &memEntry{
		key:     encoded,
		value:   append([]byte(nil), value...),
		expires: now.Add(ttl),
	}
	m.entries[encoded] = e
	heap.Push(&m.expHeap, e)
}

func (m *Memory) Get(ctx context.Context, k Key) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, ErrInvalid
	}
	encoded, err := m.encodeKey(k)
	if err != nil {
		return nil, false, err
	}
	if err = ctx.Err(); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	e, ok := m.entries[encoded]
	if ok && now.Before(e.expires) {
		m.stats.Hits++
		return append([]byte(nil), e.value...), true, nil
	}
	if ok {
		m.deleteLocked(encoded)
	}
	m.stats.Misses++
	return nil, false, nil
}

func (m *Memory) Set(ctx context.Context, k Key, value []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	encoded, err := m.encodeKey(k)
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
	m.putLocked(encoded, value, ttl, m.now())
	return nil
}

// SetNX atomically stores value only if k does not currently have an unexpired
// entry. It returns true when stored and false when an entry already existed.
func (m *Memory) SetNX(ctx context.Context, k Key, value []byte, ttl time.Duration) (bool, error) {
	if ctx == nil || ttl <= 0 {
		return false, ErrInvalid
	}
	encoded, err := m.encodeKey(k)
	if err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	if e, ok := m.entries[encoded]; ok {
		if now.Before(e.expires) {
			return false, nil
		}
		m.deleteLocked(encoded)
	}
	if f := m.flights[encoded]; f != nil {
		f.fenced = true
	}
	m.putLocked(encoded, value, ttl, now)
	return true, nil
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
	m.mu.Lock()
	prefix := m.prefix
	m.mu.Unlock()
	encoded := make([]string, len(keys))
	for i, k := range keys {
		ek, err := Encode(prefix, k)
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
		m.deleteLocked(ek)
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
	m.mu.Lock()
	prefix := m.prefix
	m.mu.Unlock()
	encoded := make([]string, len(keys))
	for i, k := range keys {
		ek, err := Encode(prefix, k)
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
			m.deleteLocked(ek)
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
	m.mu.Lock()
	prefix := m.prefix
	m.mu.Unlock()
	encoded := make([]string, len(items))
	for i, it := range items {
		ek, err := Encode(prefix, it.Key)
		if err != nil {
			return err
		}
		encoded[i] = ek
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for i, ek := range encoded {
		if f := m.flights[ek]; f != nil {
			f.fenced = true
		}
		m.putLocked(ek, items[i].Value, ttl, now)
	}
	return nil
}

// Load coalesces concurrent misses for k. Any caller (including the original
// leader) may cancel independently without poisoning remaining live waiters;
// the underlying loader context is canceled only when the last waiter leaves.
// Failed or canceled loaders never fill the cache; Set/SetNX/SetMany/Delete/
// DeleteMany fence in-flight loaders against writing stale values; panics
// release waiters cleanly and re-panic on the leader.
func (m *Memory) Load(ctx context.Context, k Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, ErrInvalid
	}
	encoded, err := m.encodeKey(k)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	now := m.now()
	if e, ok := m.entries[encoded]; ok {
		if now.Before(e.expires) {
			m.stats.Hits++
			cp := append([]byte(nil), e.value...)
			m.mu.Unlock()
			return cp, nil
		}
		m.deleteLocked(encoded)
	}
	var (
		f      *flight
		leader bool
	)
	if existing := m.flights[encoded]; existing != nil && !existing.fenced {
		f = existing
		f.waiters++
		m.stats.Coalesced++
	} else {
		leader = true
		m.stats.Misses++
		m.stats.Loads++
		loadCtx, loadCancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{
			done:    make(chan struct{}),
			cancel:  loadCancel,
			waiters: 1,
		}
		m.flights[encoded] = f
		go m.runFlight(encoded, f, loadCtx, load, ttl)
	}
	m.mu.Unlock()

	select {
	case <-ctx.Done():
		m.leaveFlight(encoded, f)
		return nil, ctx.Err()
	case <-f.done:
		if leader && f.panicked {
			panic(f.panicVal)
		}
		if f.err != nil {
			return nil, f.err
		}
		return append([]byte(nil), f.value...), nil
	}
}

func (m *Memory) runFlight(encoded string, f *flight, loadCtx context.Context, load func(context.Context) ([]byte, error), ttl time.Duration) {
	defer f.cancel()
	var (
		val      []byte
		err      error
		panicked bool
		panicVal any
	)
	func() {
		defer func() {
			if p := recover(); p != nil {
				panicked = true
				panicVal = p
				err = ErrInvalid
			}
		}()
		val, err = load(loadCtx)
		if err == nil {
			err = loadCtx.Err()
		}
	}()
	m.finishFlight(encoded, f, val, err, panicked, panicVal, ttl)
}

func (m *Memory) leaveFlight(encoded string, f *flight) {
	m.mu.Lock()
	f.waiters--
	shouldCancel := f.waiters == 0
	if shouldCancel && m.flights[encoded] == f {
		delete(m.flights, encoded)
	}
	cancel := f.cancel
	m.mu.Unlock()
	if shouldCancel && cancel != nil {
		cancel()
	}
}

func (m *Memory) finishFlight(encoded string, f *flight, value []byte, err error, panicked bool, panicVal any, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		f.value = append([]byte(nil), value...)
	}
	f.err = err
	f.panicked = panicked
	f.panicVal = panicVal
	if err == nil && !f.fenced && f.waiters > 0 {
		m.putLocked(encoded, value, ttl, m.now())
	}
	if m.flights[encoded] == f {
		delete(m.flights, encoded)
	}
	close(f.done)
}
