package ucharness

import (
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

// Clock is a deterministic, thread-safe controllable clock for time-dependent tests.
// It embeds *clock.Fake so it directly implements both clock.Clock and clock.TimerClock.
type Clock struct {
	*clock.Fake
}

// NewClock creates a Clock initialized to t (in UTC).
func NewClock(t time.Time) *Clock {
	return &Clock{Fake: clock.NewFake(t)}
}

// NewDefaultClock creates a Clock fixed at 2026-06-15T12:00:00Z.
func NewDefaultClock() *Clock {
	return NewClock(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC))
}

// NewSentinelClock creates a Clock fixed at clock.SentinelTime (2099-01-01T00:00:00Z)
// to detect any accidental fallthrough to wall-clock time.Now().
func NewSentinelClock() *Clock {
	return &Clock{Fake: clock.NewSentinelFake()}
}
