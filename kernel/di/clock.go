package di

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

const (
	clockTokenName      = "github.com/pangolin-framework/pangolin/kernel/clock.Clock"
	timerClockTokenName = "github.com/pangolin-framework/pangolin/kernel/clock.TimerClock"
)

// ClockKey is the canonical DI token for clock.Clock, matching
// module.Contract[clock.Clock]() so low-level di.Builder registrations,
// module.Resolve[clock.Clock], and constructor injection share one identity.
var ClockKey = NewKey[clock.Clock](clockTokenName)

// TimerClockKey is the canonical DI token for clock.TimerClock, matching
// module.Contract[clock.TimerClock]().
var TimerClockKey = NewKey[clock.TimerClock](timerClockTokenName)

// ClockProvider builds the canonical Singleton Provider for clock.Clock.
func ClockProvider(clk clock.Clock) Provider {
	eff := clock.EffectiveTimer(clk)
	return Provider{
		Key:      ClockKey,
		Lifetime: Singleton,
		Factory: func(context.Context, Resolver) (any, Cleanup, error) {
			return clock.Clock(eff), nil, nil
		},
	}
}

// TimerClockProvider builds the canonical Singleton Provider for clock.TimerClock.
func TimerClockProvider(clk clock.Clock) Provider {
	eff := clock.EffectiveTimer(clk)
	return Provider{
		Key:      TimerClockKey,
		Lifetime: Singleton,
		Factory: func(context.Context, Resolver) (any, Cleanup, error) {
			return eff, nil, nil
		},
	}
}

// ProvideClock registers both ClockKey and TimerClockKey as Singletons on b.
// A nil clk defaults to clock.System() via clock.EffectiveTimer.
func ProvideClock(b Builder, clk clock.Clock) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ProvideClock: builder is nil")
	}
	if err := b.Provide(ClockProvider(clk)); err != nil {
		return err
	}
	return b.Provide(TimerClockProvider(clk))
}

// ReplaceClock replaces both ClockKey and TimerClockKey on b with an audited reason.
func ReplaceClock(b Builder, clk clock.Clock, reason string) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ReplaceClock: builder is nil")
	}
	if err := b.Replace(ClockProvider(clk), reason); err != nil {
		return err
	}
	return b.Replace(TimerClockProvider(clk), reason)
}

// ResolveClock resolves clock.Clock from resolver using ClockKey.
func ResolveClock(ctx context.Context, resolver Resolver) (clock.Clock, error) {
	return ResolveKey(ctx, resolver, ClockKey)
}

// ResolveTimerClock resolves clock.TimerClock from resolver using TimerClockKey.
func ResolveTimerClock(ctx context.Context, resolver Resolver) (clock.TimerClock, error) {
	return ResolveKey(ctx, resolver, TimerClockKey)
}
