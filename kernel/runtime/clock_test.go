package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

type rootClockSvc struct {
	clk clock.Clock
}

func newRootClockSvc(clk clock.Clock) *rootClockSvc { return &rootClockSvc{clk: clk} }

type rootClockMod struct {
	observed time.Time
}

func (*rootClockMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "clockmod", Version: "0.1.0"}
}

func (*rootClockMod) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), newRootClockSvc)
}

func (m *rootClockMod) Start(ctx context.Context, rt module.Runtime) error {
	svc, err := module.Resolve[*rootClockSvc](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.observed = svc.clk.Now()
	return nil
}

func TestRuntimeBuiltInClockLegacyAndRoot(t *testing.T) {
	defaults := []config.Source{{Name: "defaults", Values: map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
	}}}

	fake := clock.NewSentinelFake()

	// Legacy Host.Start
	var legacyObserved time.Time
	legacyHost, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fake,
	}, defaults)
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}
	if err := legacyHost.Start(t.Context(), []module.Module{{
		Name:    "legacy",
		Version: "0.1.0",
		Start: func(ctx context.Context, rt module.Runtime) error {
			clk, err := di.ResolveClock(ctx, rt.Services())
			if err != nil {
				return err
			}
			legacyObserved = clk.Now()
			return nil
		},
	}}); err != nil {
		t.Fatalf("legacy Start: %v", err)
	}
	if err := legacyHost.Stop(t.Context()); err != nil {
		t.Fatalf("legacy Stop: %v", err)
	}
	if !legacyObserved.Equal(clock.SentinelTime) {
		t.Fatalf("legacy observed %v, want %v", legacyObserved, clock.SentinelTime)
	}

	// Root StartRoot
	mod := &rootClockMod{}
	rootHost, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fake,
	}, defaults)
	if err != nil {
		t.Fatalf("runtime.New root: %v", err)
	}
	if err := runtime.StartRoot(t.Context(), rootHost, mod); err != nil {
		t.Fatalf("StartRoot: %v", err)
	}
	if err := rootHost.Stop(t.Context()); err != nil {
		t.Fatalf("root Stop: %v", err)
	}
	if !mod.observed.Equal(clock.SentinelTime) {
		t.Fatalf("root observed %v, want %v", mod.observed, clock.SentinelTime)
	}
}
