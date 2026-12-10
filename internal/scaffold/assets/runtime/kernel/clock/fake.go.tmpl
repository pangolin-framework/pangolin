package clock

import (
	"context"
	"sort"
	"sync"
	"time"
)

// SentinelTime is a deterministic UTC timestamp far removed from real wall-clock
// years. Injecting NewSentinelFake() in unit and database integration tests
// makes any accidental wall-clock or SQL now() leak fail loudly instead of
// hiding behind near-present timestamps.
var SentinelTime = time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)

type fakeEvent struct {
	id       uint64
	deadline time.Time
	period   time.Duration // > 0 for tickers
	ch       chan time.Time
	fn       func() // non-nil for AfterFunc
	active   bool
}

// Fake is a thread-safe, deterministic virtual Clock and TimerClock for tests.
// Calling Advance or Set fires due timers, tickers, and AfterFunc callbacks in
// chronological order without waiting on real wall-clock time.
type Fake struct {
	mu       sync.Mutex
	now      time.Time
	setGen   uint64
	nextID   uint64
	events   []*fakeEvent
	waiterCh chan struct{}
}

var _ TimerClock = (*Fake)(nil)

// NewFake creates a Fake clock initialized to start (in UTC).
// A zero start defaults to SentinelTime.
func NewFake(start time.Time) *Fake {
	if start.IsZero() {
		start = SentinelTime
	}
	return &Fake{
		now:      start.UTC(),
		waiterCh: make(chan struct{}),
	}
}

// NewSentinelFake creates a Fake clock fixed at SentinelTime (2099-01-01T00:00:00Z).
func NewSentinelFake() *Fake {
	return NewFake(SentinelTime)
}

// Now returns the current virtual UTC time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Set moves the virtual clock to t (UTC). When t is after the current virtual
// time, all due timers, tickers, and AfterFunc callbacks fire in chronological
// order up to t.
func (f *Fake) Set(t time.Time) {
	target := t.UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !target.After(f.now) {
		f.now = target
		f.setGen++
		return
	}
	f.advanceLocked(target)
}

// Advance moves the virtual clock forward by d (ignoring non-positive d),
// firing due timers, tickers, and AfterFunc callbacks in chronological order,
// and returns the new virtual UTC time. Forward Advance calls never regress
// virtual time even if an AfterFunc callback or concurrent goroutine advances
// the clock further.
func (f *Fake) Advance(d time.Duration) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d <= 0 {
		return f.now
	}
	target := f.now.Add(d)
	f.advanceLocked(target)
	return f.now
}

func (f *Fake) invokeCallbackLocked(cb func()) {
	f.mu.Unlock()
	defer f.mu.Lock()
	cb()
}

func (f *Fake) advanceLocked(target time.Time) {
	startGen := f.setGen
	for {
		if f.setGen != startGen || f.now.After(target) {
			return
		}
		ev := f.earliestDueLocked(target)
		if ev == nil {
			if target.After(f.now) {
				f.now = target
			}
			return
		}
		fireAt := ev.deadline
		if fireAt.After(f.now) {
			f.now = fireAt
		}
		if ev.period > 0 {
			// Ticker: non-blocking send to cap-1 channel and O(1) skip if already full.
			select {
			case ev.ch <- fireAt:
			default:
			}
			next := ev.deadline.Add(ev.period)
			if !next.After(target) {
				// Fast-forward remaining ticks up to target so huge Advance calls stay O(1).
				skips := target.Sub(next) / ev.period
				lastDue := next.Add(skips * ev.period)
				select {
				case ev.ch <- lastDue:
				default:
				}
				ev.deadline = lastDue.Add(ev.period)
			} else {
				ev.deadline = next
			}
			continue
		}
		ev.active = false
		f.removeEventLocked(ev)
		if ev.fn != nil {
			f.invokeCallbackLocked(ev.fn)
			continue
		}
		select {
		case ev.ch <- fireAt:
		default:
		}
	}
}

func (f *Fake) earliestDueLocked(target time.Time) *fakeEvent {
	var best *fakeEvent
	for _, ev := range f.events {
		if !ev.active || ev.deadline.After(target) {
			continue
		}
		if best == nil || ev.deadline.Before(best.deadline) || (ev.deadline.Equal(best.deadline) && ev.id < best.id) {
			best = ev
		}
	}
	return best
}

func (f *Fake) addEventLocked(ev *fakeEvent) {
	f.nextID++
	ev.id = f.nextID
	ev.active = true
	f.events = append(f.events, ev)
	f.notifyWaitersLocked()
}

func (f *Fake) removeEventLocked(target *fakeEvent) {
	for i, ev := range f.events {
		if ev == target {
			f.events = append(f.events[:i], f.events[i+1:]...)
			f.notifyWaitersLocked()
			return
		}
	}
}

func (f *Fake) notifyWaitersLocked() {
	close(f.waiterCh)
	f.waiterCh = make(chan struct{})
}

// PendingWaiters returns the number of currently active virtual timers,
// tickers, AfterFunc callbacks, and Sleep waiters registered on f.
func (f *Fake) PendingWaiters() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.events)
}

// WaitForWaiters blocks until at least minCount active timers/tickers/sleepers
// are registered on f, or until ctx is canceled. This enables race-free test
// synchronization without wall-clock sleeps.
func (f *Fake) WaitForWaiters(ctx context.Context, minCount int) error {
	for {
		f.mu.Lock()
		if len(f.events) >= minCount {
			f.mu.Unlock()
			return nil
		}
		ch := f.waiterCh
		f.mu.Unlock()
		if ctx == nil {
			<-ch
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

// NewTimer creates a controllable single-shot Timer firing after d virtual time.
func (f *Fake) NewTimer(d time.Duration) Timer {
	ch := make(chan time.Time, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	ev := &fakeEvent{ch: ch}
	if d <= 0 {
		ch <- f.now
		return &fakeTimer{fake: f, ev: ev}
	}
	ev.deadline = f.now.Add(d)
	f.addEventLocked(ev)
	return &fakeTimer{fake: f, ev: ev}
}

// NewTicker creates a controllable periodic Ticker firing every d virtual time.
// Like time.NewTicker, a non-positive d panics.
func (f *Fake) NewTicker(d time.Duration) Ticker {
	if d <= 0 {
		panic("clock: non-positive interval for NewTicker")
	}
	ch := make(chan time.Time, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	ev := &fakeEvent{
		deadline: f.now.Add(d),
		period:   d,
		ch:       ch,
	}
	f.addEventLocked(ev)
	return &fakeTicker{fake: f, ev: ev}
}

// AfterFunc schedules fn to run once d virtual time elapses.
// If d <= 0, fn runs asynchronously immediately (matching time.AfterFunc).
func (f *Fake) AfterFunc(d time.Duration, fn func()) Timer {
	if fn == nil {
		fn = func() {}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ev := &fakeEvent{fn: fn}
	if d <= 0 {
		go fn()
		return &fakeTimer{fake: f, ev: ev}
	}
	ev.deadline = f.now.Add(d)
	f.addEventLocked(ev)
	return &fakeTimer{fake: f, ev: ev}
}

// Sleep waits until d virtual time elapses or ctx is canceled.
func (f *Fake) Sleep(ctx context.Context, d time.Duration) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if d <= 0 {
		return nil
	}
	t := f.NewTimer(d)
	defer t.Stop()
	if ctx == nil {
		<-t.C()
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

// JumpToDSTForward sets the clock just before the spring-forward transition in
// loc for year (for example, America/New_York 02:00 -> 03:00 on the second
// Sunday of March).
func (f *Fake) JumpToDSTForward(loc *time.Location, year int) time.Time {
	t := findDSTTransition(loc, year, true)
	f.Set(t)
	return t
}

// JumpToDSTBackward sets the clock just before the fall-back transition in loc
// for year (for example, America/New_York 02:00 -> 01:00 on the first Sunday
// of November).
func (f *Fake) JumpToDSTBackward(loc *time.Location, year int) time.Time {
	t := findDSTTransition(loc, year, false)
	f.Set(t)
	return t
}

func findDSTTransition(loc *time.Location, year int, forward bool) time.Time {
	if loc == nil {
		loc = time.UTC
	}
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

// Snapshots returns sorted deadlines of pending virtual events (diagnostic helper).
func (f *Fake) Snapshots() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]time.Time, 0, len(f.events))
	for _, ev := range f.events {
		if ev.active {
			out = append(out, ev.deadline)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

type fakeTimer struct {
	fake *Fake
	ev   *fakeEvent
}

func (t *fakeTimer) C() <-chan time.Time {
	return t.ev.ch
}

func drainChannel(ch chan time.Time) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
	}
}

func (t *fakeTimer) Stop() bool {
	t.fake.mu.Lock()
	defer t.fake.mu.Unlock()
	wasActive := t.ev.active
	t.ev.active = false
	t.fake.removeEventLocked(t.ev)
	drainChannel(t.ev.ch)
	return wasActive
}

func (t *fakeTimer) Reset(d time.Duration) bool {
	t.fake.mu.Lock()
	defer t.fake.mu.Unlock()
	wasActive := t.ev.active
	if wasActive {
		t.ev.active = false
		t.fake.removeEventLocked(t.ev)
	}
	drainChannel(t.ev.ch)
	if d <= 0 {
		if t.ev.fn != nil {
			go t.ev.fn()
		} else {
			select {
			case t.ev.ch <- t.fake.now:
			default:
			}
		}
		return wasActive
	}
	t.ev.deadline = t.fake.now.Add(d)
	t.fake.addEventLocked(t.ev)
	return wasActive
}

type fakeTicker struct {
	fake *Fake
	ev   *fakeEvent
}

func (t *fakeTicker) C() <-chan time.Time {
	return t.ev.ch
}

func (t *fakeTicker) Stop() {
	t.fake.mu.Lock()
	defer t.fake.mu.Unlock()
	t.ev.active = false
	t.fake.removeEventLocked(t.ev)
	drainChannel(t.ev.ch)
}

func (t *fakeTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("clock: non-positive interval for Ticker.Reset")
	}
	t.fake.mu.Lock()
	defer t.fake.mu.Unlock()
	if t.ev.active {
		t.ev.active = false
		t.fake.removeEventLocked(t.ev)
	}
	drainChannel(t.ev.ch)
	t.ev.period = d
	t.ev.deadline = t.fake.now.Add(d)
	t.fake.addEventLocked(t.ev)
}
