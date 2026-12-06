package ratelimit

import (
	"context"
	"math"
	"sync"
	"time"
)

const (
	defaultMemoryMaxEntries = 65536
	memoryGCInterval        = 1024
)

type fixedEntry struct {
	windowID int64
	count    int64
	resetAt  time.Time
}

type slidingEntry struct {
	windowID  int64
	curCount  int64
	prevCount int64
	expiresAt time.Time
}

type bucketEntry struct {
	tokens   float64
	lastTime time.Time
	fullAt   time.Time
}

type calendarEntry struct {
	count   int64
	resetAt time.Time
}

// MemoryStore is a thread-safe in-process Store implementing all four rate
// limiting algorithms with identical semantics to the Redis Lua backend.
type MemoryStore struct {
	mu         sync.Mutex
	fixed      map[string]fixedEntry
	sliding    map[string]slidingEntry
	buckets    map[string]bucketEntry
	calendar   map[string]calendarEntry
	maxEntries int
	ops        uint64
}

// NewMemoryStore creates an in-process rate limit Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		fixed:      make(map[string]fixedEntry),
		sliding:    make(map[string]slidingEntry),
		buckets:    make(map[string]bucketEntry),
		calendar:   make(map[string]calendarEntry),
		maxEntries: defaultMemoryMaxEntries,
	}
}

func (m *MemoryStore) totalEntriesLocked() int {
	return len(m.fixed) + len(m.sliding) + len(m.buckets) + len(m.calendar)
}

func (m *MemoryStore) gcExpiredLocked(now time.Time) {
	for k, e := range m.fixed {
		if !now.Before(e.resetAt) {
			delete(m.fixed, k)
		}
	}
	for k, e := range m.sliding {
		if !now.Before(e.expiresAt) {
			delete(m.sliding, k)
		}
	}
	for k, e := range m.buckets {
		if !now.Before(e.fullAt) {
			delete(m.buckets, k)
		}
	}
	for k, e := range m.calendar {
		if !now.Before(e.resetAt) {
			delete(m.calendar, k)
		}
	}
}

func (m *MemoryStore) prepareWriteLocked(now time.Time, exists bool) error {
	m.ops++
	ranGC := false
	if m.ops%memoryGCInterval == 0 {
		m.gcExpiredLocked(now)
		ranGC = true
	}
	if !exists && m.maxEntries > 0 && m.totalEntriesLocked() >= m.maxEntries {
		if !ranGC {
			m.gcExpiredLocked(now)
		}
		if m.totalEntriesLocked() >= m.maxEntries {
			return ErrBackendUnavailable
		}
	}
	return nil
}

func floorDivMod(n, d int64) (q, r int64) {
	q = n / d
	r = n % d
	if r < 0 {
		r += d
		q--
	}
	return q, r
}

func clampDuration(sec float64) time.Duration {
	if sec <= 0 || math.IsNaN(sec) {
		return 0
	}
	ns := math.Ceil(sec * float64(time.Second))
	if ns >= float64(math.MaxInt64) || math.IsInf(ns, 0) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ns)
}

func (m *MemoryStore) AllowFixedWindow(ctx context.Context, key string, limit, cost int64, window time.Duration, now time.Time) (Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || cost <= 0 || window <= 0 {
		return Decision{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	winNS := window.Nanoseconds()
	winID, _ := floorDivMod(now.UnixNano(), winNS)
	resetAt := time.Unix(0, (winID+1)*winNS).UTC()

	e, ok := m.fixed[key]
	if !ok || e.windowID != winID {
		e = fixedEntry{windowID: winID, count: 0, resetAt: resetAt}
	}
	if cost > limit-e.count {
		retry := resetAt.Sub(now)
		if retry < 0 {
			retry = 0
		}
		return Decision{
			Allowed:    false,
			Limit:      limit,
			Remaining:  max(0, limit-e.count),
			ResetAt:    resetAt,
			RetryAfter: retry,
		}, nil
	}
	if err := m.prepareWriteLocked(now, ok); err != nil {
		return Decision{}, err
	}
	e.count += cost
	m.fixed[key] = e
	return Decision{
		Allowed:   true,
		Limit:     limit,
		Remaining: limit - e.count,
		ResetAt:   resetAt,
	}, nil
}

func (m *MemoryStore) AllowSlidingWindow(ctx context.Context, key string, limit, cost int64, window time.Duration, now time.Time) (Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || cost <= 0 || window <= 0 {
		return Decision{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	winNS := window.Nanoseconds()
	winID, remNS := floorDivMod(now.UnixNano(), winNS)
	elapsed := float64(remNS) / float64(winNS)
	prevWeight := 1.0 - elapsed
	resetAt := time.Unix(0, (winID+1)*winNS).UTC()
	expiresAt := resetAt.Add(window)

	e, ok := m.sliding[key]
	if !ok {
		e = slidingEntry{windowID: winID, expiresAt: expiresAt}
	} else if e.windowID == winID-1 {
		e = slidingEntry{windowID: winID, prevCount: e.curCount, curCount: 0, expiresAt: expiresAt}
	} else if e.windowID != winID {
		e = slidingEntry{windowID: winID, expiresAt: expiresAt}
	}

	effective := float64(e.prevCount)*prevWeight + float64(e.curCount)
	if cost > limit-e.curCount || effective+float64(cost) > float64(limit) {
		retry := time.Duration(math.Ceil(prevWeight * float64(window)))
		if e.prevCount == 0 || retry <= 0 {
			retry = resetAt.Sub(now)
		}
		if retry < 0 {
			retry = 0
		}
		var rem int64
		if effective < float64(limit) {
			rem = max(int64(0), limit-int64(math.Ceil(effective)))
		}
		return Decision{
			Allowed:    false,
			Limit:      limit,
			Remaining:  rem,
			ResetAt:    resetAt,
			RetryAfter: retry,
		}, nil
	}
	if err := m.prepareWriteLocked(now, ok); err != nil {
		return Decision{}, err
	}
	e.curCount += cost
	e.expiresAt = expiresAt
	m.sliding[key] = e
	effectiveAfter := float64(e.prevCount)*prevWeight + float64(e.curCount)
	var rem int64
	if effectiveAfter < float64(limit) {
		rem = max(int64(0), limit-int64(math.Ceil(effectiveAfter)))
	}
	return Decision{
		Allowed:   true,
		Limit:     limit,
		Remaining: rem,
		ResetAt:   resetAt,
	}, nil
}

func (m *MemoryStore) AllowTokenBucket(ctx context.Context, key string, limit, burst, cost int64, refillWindow time.Duration, now time.Time) (Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || burst <= 0 || cost <= 0 || refillWindow <= 0 {
		return Decision{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	ratePerSec := float64(limit) / refillWindow.Seconds()
	if ratePerSec <= 0 || math.IsInf(ratePerSec, 0) || math.IsNaN(ratePerSec) {
		return Decision{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	capF := float64(burst)
	e, ok := m.buckets[key]
	if !ok {
		e = bucketEntry{tokens: capF, lastTime: now}
	} else {
		delta := now.Sub(e.lastTime).Seconds()
		if delta > 0 {
			e.tokens = math.Min(capF, e.tokens+delta*ratePerSec)
			e.lastTime = now
		}
	}
	costF := float64(cost)
	if e.tokens < costF {
		deficit := costF - e.tokens
		retry := clampDuration(deficit / ratePerSec)
		fullDur := clampDuration((capF - e.tokens) / ratePerSec)
		if fullDur <= 0 {
			fullDur = refillWindow
		}
		e.fullAt = now.Add(fullDur)
		if ok {
			m.buckets[key] = e
		}
		return Decision{
			Allowed:    false,
			Limit:      burst,
			Remaining:  int64(math.Floor(e.tokens)),
			ResetAt:    now.Add(retry).UTC(),
			RetryAfter: retry,
		}, nil
	}
	if err := m.prepareWriteLocked(now, ok); err != nil {
		return Decision{}, err
	}
	e.tokens -= costF
	fullDur := clampDuration((capF - e.tokens) / ratePerSec)
	resetAt := now.Add(fullDur).UTC()
	e.fullAt = resetAt
	m.buckets[key] = e
	return Decision{
		Allowed:   true,
		Limit:     burst,
		Remaining: int64(math.Floor(e.tokens)),
		ResetAt:   resetAt,
	}, nil
}

func (m *MemoryStore) AllowCalendarWindow(ctx context.Context, key string, limit, cost int64, windowEnd, now time.Time) (Decision, error) {
	if ctx == nil || key == "" || limit <= 0 || cost <= 0 || !windowEnd.After(now) {
		return Decision{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	e, ok := m.calendar[key]
	if !ok || !now.Before(e.resetAt) {
		e = calendarEntry{count: 0, resetAt: windowEnd.UTC()}
	}
	if cost > limit-e.count {
		retry := e.resetAt.Sub(now)
		if retry < 0 {
			retry = 0
		}
		return Decision{
			Allowed:    false,
			Limit:      limit,
			Remaining:  max(0, limit-e.count),
			ResetAt:    e.resetAt,
			RetryAfter: retry,
		}, nil
	}
	if err := m.prepareWriteLocked(now, ok); err != nil {
		return Decision{}, err
	}
	e.count += cost
	m.calendar[key] = e
	return Decision{
		Allowed:   true,
		Limit:     limit,
		Remaining: limit - e.count,
		ResetAt:   e.resetAt,
	}, nil
}

var _ Store = (*MemoryStore)(nil)
