package di_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
)

func TestProvideReplaceResolveClock(t *testing.T) {
	if err := di.ProvideClock(nil, nil); err == nil {
		t.Fatal("expected error for nil builder in ProvideClock")
	}
	if err := di.ReplaceClock(nil, nil, "reason"); err == nil {
		t.Fatal("expected error for nil builder in ReplaceClock")
	}

	reg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := di.ProvideClock(reg, nil); err != nil {
		t.Fatalf("ProvideClock default: %v", err)
	}
	if err := di.ProvideClock(reg, nil); err == nil {
		t.Fatal("expected duplicate ProvideClock error")
	}

	fake := clock.NewSentinelFake()
	if err := di.ReplaceClock(reg, fake, "deterministic test clock"); err != nil {
		t.Fatalf("ReplaceClock: %v", err)
	}

	c, err := reg.Seal(t.Context())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer func() { _ = c.Close(t.Context()) }()

	gotClk, err := di.ResolveClock(t.Context(), c)
	if err != nil {
		t.Fatalf("ResolveClock: %v", err)
	}
	gotTimer, err := di.ResolveTimerClock(t.Context(), c)
	if err != nil {
		t.Fatalf("ResolveTimerClock: %v", err)
	}
	if !gotClk.Now().Equal(clock.SentinelTime) || !gotTimer.Now().Equal(clock.SentinelTime) {
		t.Fatalf("resolved clocks mismatch: %v / %v", gotClk.Now(), gotTimer.Now())
	}
	fake.Advance(3 * time.Minute)
	if !gotClk.Now().Equal(clock.SentinelTime.Add(3 * time.Minute)) {
		t.Fatalf("clock did not track fake advance: %v", gotClk.Now())
	}
}
