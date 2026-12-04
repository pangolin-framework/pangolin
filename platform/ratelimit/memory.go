package ratelimit

import (
	"context"
	"math"
	"sync"
	"time"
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
}

type bucketEntry struct {
	tokens   float64
	lastTime time.Time
}

type calendarEntry struct {
	count   int64
	resetAt time.Time
}

// MemoryStore is a thread-safe in-process Store implementing all four rate
// limiting algorithms with identical semantics to the Redis Lua backend.
type MemoryStore struct {
	mu       sync.Mutex
	fixed    map[string]fixedEntry
	sliding  map[string]slidingEntry
	buckets  map[string]bucketEntry
	calendar map[string]calendarEntry
}

// NewMemoryStore creates an in-process rate limit Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		fixed:    make(map[string]fixedEntry),
		sliding:  make(map[string]slidingEntry),
		buckets:  make(map[string]bucketEntry),
		calendar: make(map[string]calendarEntry),
	}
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
	winID := now.UnixNano() / winNS
	resetAt := time.Unix(0, (winID+1)*winNS).UTC()

	e, ok := m.fixed[key]
	if !ok || e.windowID != winID {
		e = fixedEntry{windowID: winID, count: 0, resetAt: resetAt}
	}
	if e.count+cost > limit {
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
	nowNS := now.UnixNano()
	winID := nowNS / winNS
	elapsed := float64(nowNS%winNS) / float64(winNS)
	prevWeight := 1.0 - elapsed
	resetAt := time.Unix(0, (winID+1)*winNS).UTC()

	e, ok := m.sliding[key]
	if !ok {
		e = slidingEntry{windowID: winID}
	} else if e.windowID == winID-1 {
		e = slidingEntry{windowID: winID, prevCount: e.curCount, curCount: 0}
	} else if e.windowID != winID {
		e = slidingEntry{windowID: winID}
	}

	effective := float64(e.prevCount)*prevWeight + float64(e.curCount)
	if effective+float64(cost) > float64(limit) {
		retry := time.Duration(math.Ceil(prevWeight * float64(window)))
		if e.prevCount == 0 || retry <= 0 {
			retry = resetAt.Sub(now)
		}
		if retry < 0 {
			retry = 0
		}
		rem := max(int64(0), limit-int64(math.Ceil(effective)))
		return Decision{
			Allowed:    false,
			Limit:      limit,
			Remaining:  rem,
			ResetAt:    resetAt,
			RetryAfter: retry,
		}, nil
	}
	e.curCount += cost
	m.sliding[key] = e
	effectiveAfter := float64(e.prevCount)*prevWeight + float64(e.curCount)
	rem := max(int64(0), limit-int64(math.Ceil(effectiveAfter)))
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
	m.mu.Lock()
	defer m.mu.Unlock()

	ratePerSec := float64(limit) / refillWindow.Seconds()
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
		waitSec := deficit / ratePerSec
		retry := time.Duration(math.Ceil(waitSec * float64(time.Second)))
		m.buckets[key] = e
		return Decision{
			Allowed:    false,
			Limit:      burst,
			Remaining:  int64(math.Floor(e.tokens)),
			ResetAt:    now.Add(retry).UTC(),
			RetryAfter: retry,
		}, nil
	}
	e.tokens -= costF
	m.buckets[key] = e
	fullSec := (capF - e.tokens) / ratePerSec
	resetAt := now.Add(time.Duration(math.Ceil(fullSec * float64(time.Second)))).UTC()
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
	if e.count+cost > limit {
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
