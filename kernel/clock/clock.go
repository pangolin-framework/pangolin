// Package clock provides the canonical, zero-dependency injectable clock and
// controllable timer abstractions for panGOlin framework and business modules.
//
// Production code MUST obtain current time and timers via an injected Clock or
// TimerClock rather than calling time.Now, time.Since, time.Until, time.Sleep,
// time.NewTimer, time.NewTicker, or SQL now() directly. This boundary is
// enforced statically by tools/archguard (EnforceClockDiscipline).
package clock

import (
	"context"
	"reflect"
	"time"
)

// Clock is the minimal injectable time source shared across all layers
// (domain, application, persistence, platform, security, transport, modules).
// Implementations MUST return UTC timestamps.
type Clock interface {
	Now() time.Time
}

// Timer represents a single-shot controllable timer analogous to *time.Timer.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// Ticker represents a periodic controllable ticker analogous to *time.Ticker.
type Ticker interface {
	C() <-chan time.Time
	Stop()
	Reset(d time.Duration)
}

// TimerClock extends Clock with controllable timers, tickers, callbacks, and
// context-aware sleep for infrastructure loops (worker polling, lock renewal,
// keepalive, retry backoff). Both System() and *Fake implement TimerClock.
type TimerClock interface {
	Clock
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
	AfterFunc(d time.Duration, f func()) Timer
	Sleep(ctx context.Context, d time.Duration) error
}

// Func adapts a plain func() time.Time into a Clock. A nil Func falls back to
// System().Now().
type Func func() time.Time

// Now implements Clock, returning the function's timestamp normalized to UTC.
func (f Func) Now() time.Time {
	if f == nil {
		return time.Now().UTC()
	}
	return f().UTC()
}

// System returns the singleton OS wall-clock TimerClock implementation.
// Calling System() inline inside business or platform logic is forbidden by
// tools/archguard; wire it only at composition roots (kernel/runtime,
// kernel/app, cmd/) or via Effective on an injected Clock parameter/field.
func System() TimerClock {
	return systemClock{}
}

// Effective returns c when non-nil (and not a typed-nil), or System() when nil.
// Standalone constructors SHOULD call Effective on their injected Clock field
// or parameter rather than referencing time.Now or clock.System directly.
func Effective(c Clock) Clock {
	if isNilClock(c) {
		return systemClock{}
	}
	return c
}

// EffectiveTimer returns c as a TimerClock when it implements TimerClock.
// If c is nil (or typed-nil), System() is returned. If c implements only Clock,
// EffectiveTimer combines c.Now() with system timers.
func EffectiveTimer(c Clock) TimerClock {
	if isNilClock(c) {
		return systemClock{}
	}
	if tc, ok := c.(TimerClock); ok {
		return tc
	}
	return hybridTimerClock{Clock: c, timers: systemClock{}}
}

// Since returns the duration elapsed since t according to Effective(c).
func Since(c Clock, t time.Time) time.Duration {
	return Effective(c).Now().Sub(t)
}

// Until returns the duration until t according to Effective(c).
func Until(c Clock, t time.Time) time.Duration {
	return t.Sub(Effective(c).Now())
}

// NowFunc returns a UTC-normalized func() time.Time backed by Effective(c).
func NowFunc(c Clock) func() time.Time {
	eff := Effective(c)
	return func() time.Time { return eff.Now().UTC() }
}

func isNilClock(c Clock) bool {
	if c == nil {
		return true
	}
	v := reflect.ValueOf(c)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

type systemClock struct{}

func (systemClock) Now() time.Time {
	return time.Now().UTC()
}

func (systemClock) NewTimer(d time.Duration) Timer {
	return &sysTimer{t: time.NewTimer(d)}
}

func (systemClock) NewTicker(d time.Duration) Ticker {
	return &sysTicker{t: time.NewTicker(d)}
}

func (systemClock) AfterFunc(d time.Duration, f func()) Timer {
	if f == nil {
		f = func() {}
	}
	return &sysAfterFunc{t: time.AfterFunc(d, f)}
}

func (systemClock) Sleep(ctx context.Context, d time.Duration) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	if ctx == nil {
		<-t.C
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type sysTimer struct {
	t *time.Timer
}

func (s *sysTimer) C() <-chan time.Time        { return s.t.C }
func (s *sysTimer) Stop() bool                 { return s.t.Stop() }
func (s *sysTimer) Reset(d time.Duration) bool { return s.t.Reset(d) }

type sysAfterFunc struct {
	t *time.Timer
}

func (s *sysAfterFunc) C() <-chan time.Time        { return nil }
func (s *sysAfterFunc) Stop() bool                 { return s.t.Stop() }
func (s *sysAfterFunc) Reset(d time.Duration) bool { return s.t.Reset(d) }

type sysTicker struct {
	t *time.Ticker
}

func (s *sysTicker) C() <-chan time.Time   { return s.t.C }
func (s *sysTicker) Stop()                 { s.t.Stop() }
func (s *sysTicker) Reset(d time.Duration) { s.t.Reset(d) }

type hybridTimerClock struct {
	Clock
	timers systemClock
}

func (h hybridTimerClock) NewTimer(d time.Duration) Timer { return h.timers.NewTimer(d) }
func (h hybridTimerClock) NewTicker(d time.Duration) Ticker {
	return h.timers.NewTicker(d)
}
func (h hybridTimerClock) AfterFunc(d time.Duration, f func()) Timer {
	return h.timers.AfterFunc(d, f)
}
func (h hybridTimerClock) Sleep(ctx context.Context, d time.Duration) error {
	return h.timers.Sleep(ctx, d)
}
