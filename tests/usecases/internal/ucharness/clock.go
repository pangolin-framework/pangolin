package ucharness

import (
	"sync"
	"time"
)

// Clock is a deterministic, thread-safe controllable clock for time-dependent tests.
type Clock struct {
	mu  sync.RWMutex
	now time.Time
}

// NewClock creates a Clock initialized to t (in UTC).
func NewClock(t time.Time) *Clock {
	return &Clock{now: t.UTC()}
}

// NewDefaultClock creates a Clock fixed at 2026-06-15T12:00:00Z.
func NewDefaultClock() *Clock {
	return NewClock(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC))
}

// Now returns the current clock time (compatible with func() time.Time options).
func (c *Clock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

// Set sets the clock to t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t.UTC()
	c.mu.Unlock()
}

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	return t
}

// JumpToDSTForward jumps the clock just before the spring-forward transition in loc for year.
// For example, America/New_York spring forward is the second Sunday of March at 02:00 -> 03:00.
func (c *Clock) JumpToDSTForward(loc *time.Location, year int) time.Time {
	t := findDSTTransition(loc, year, true)
	c.Set(t)
	return t
}

// JumpToDSTBackward jumps the clock just before the fall-back transition in loc for year.
// For example, America/New_York fall back is the first Sunday of November at 02:00 -> 01:00.
func (c *Clock) JumpToDSTBackward(loc *time.Location, year int) time.Time {
	t := findDSTTransition(loc, year, false)
	c.Set(t)
	return t
}

func findDSTTransition(loc *time.Location, year int, forward bool) time.Time {
	cur := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	_, prevOff := cur.In(loc).Zone()
	for cur.Before(end) {
		next := cur.Add(30 * time.Minute)
		_, nextOff := next.In(loc).Zone()
		if forward && nextOff > prevOff {
			return cur.Add(29 * time.Minute)
		}
		if !forward && nextOff < prevOff {
			return cur.Add(29 * time.Minute)
		}
		prevOff = nextOff
		cur = next
	}
	return time.Date(year, 6, 1, 0, 0, 0, 0, time.UTC)
}
