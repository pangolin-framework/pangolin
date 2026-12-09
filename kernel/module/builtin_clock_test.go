package module_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type clockConsumerMod struct{}

func (*clockConsumerMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "consumer", Version: "0.1.0"}
}

type clockConsumerSvc struct {
	clk clock.Clock
	tc  clock.TimerClock
}

func newClockConsumerSvc(clk clock.Clock, tc clock.TimerClock) *clockConsumerSvc {
	return &clockConsumerSvc{clk: clk, tc: tc}
}

type customFakeClock struct {
	*clock.Fake
}

func TestCompositionBuiltInClockVisibilityAndReplacement(t *testing.T) {
	if di.ClockKey.Name() != module.Contract[clock.Clock]().Name() {
		t.Fatalf("ClockKey name %q != Contract[clock.Clock] %q", di.ClockKey.Name(), module.Contract[clock.Clock]().Name())
	}
	if di.TimerClockKey.Name() != module.Contract[clock.TimerClock]().Name() {
		t.Fatalf("TimerClockKey name %q != Contract[clock.TimerClock] %q", di.TimerClockKey.Name(), module.Contract[clock.TimerClock]().Name())
	}

	plan, err := module.LoadRoot(&clockConsumerMod{})
	if err != nil {
		t.Fatalf("LoadRoot: %v", err)
	}
	comp, err := module.NewComposition(plan, time.Second)
	if err != nil {
		t.Fatalf("NewComposition: %v", err)
	}
	fake := clock.NewSentinelFake()
	if err := comp.ProvideBuiltIn(di.ClockProvider(fake)); err != nil {
		t.Fatalf("ProvideBuiltIn Clock: %v", err)
	}
	if err := comp.ProvideBuiltIn(di.TimerClockProvider(fake)); err != nil {
		t.Fatalf("ProvideBuiltIn TimerClock: %v", err)
	}
	// Duplicate built-in and invalid built-in guards.
	if err := comp.ProvideBuiltIn(di.ClockProvider(fake)); err == nil {
		t.Fatal("expected duplicate ProvideBuiltIn error")
	}
	if err := comp.ProvideBuiltIn(di.Provider{}); err == nil {
		t.Fatal("expected invalid key error")
	}
	if err := comp.ProvideBuiltIn(di.Provider{Key: di.NewKey[string]("x"), Lifetime: di.Singleton}); err == nil {
		t.Fatal("expected nil factory error")
	}
	if err := comp.ProvideBuiltIn(di.Provider{
		Key:       di.NewKey[string]("y"),
		Lifetime:  di.Singleton,
		DependsOn: []di.Token{nil},
		Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "y", nil, nil },
	}); err == nil {
		t.Fatal("expected invalid dep error")
	}

	svcs, err := comp.Services("consumer")
	if err != nil {
		t.Fatalf("Services: %v", err)
	}
	// Module cannot re-export or duplicate built-in clock without Replace.
	if err := svcs.Export(module.Contract[clock.Clock]()); err == nil {
		t.Fatal("expected duplicate Export of built-in Clock to fail")
	}
	if err := comp.Provide("consumer", di.ClockProvider(fake)); err == nil {
		t.Fatal("expected duplicate Provide of built-in Clock to fail")
	}
	if err := module.AddSingleton(svcs, newClockConsumerSvc); err != nil {
		t.Fatalf("AddSingleton consumer: %v", err)
	}
	comp.Revoke("consumer")

	container, err := comp.Seal(t.Context())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer func() { _ = container.Close(t.Context()) }()
	if err := comp.ProvideBuiltIn(di.Provider{Key: di.NewKey[string]("late"), Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "", nil, nil }}); err == nil {
		t.Fatal("expected sealed error on ProvideBuiltIn")
	}

	lr, err := comp.LifecycleResolver("consumer")
	if err != nil {
		t.Fatalf("LifecycleResolver: %v", err)
	}
	svc, err := module.Resolve[*clockConsumerSvc](t.Context(), lr)
	if err != nil {
		t.Fatalf("Resolve consumer: %v", err)
	}
	if !svc.clk.Now().Equal(clock.SentinelTime) || !svc.tc.Now().Equal(clock.SentinelTime) {
		t.Fatalf("injected clocks wrong: %v / %v", svc.clk.Now(), svc.tc.Now())
	}
	gotClk, err := module.Resolve[clock.Clock](t.Context(), lr)
	if err != nil || !gotClk.Now().Equal(clock.SentinelTime) {
		t.Fatalf("LifecycleResolver direct Resolve[clock.Clock]: err=%v", err)
	}
}

func TestCompositionBuiltInClockReplaceContractAndLowLevelReplace(t *testing.T) {
	// 1. ReplaceContract path with reason logged.
	plan, err := module.LoadRoot(&clockConsumerMod{})
	if err != nil {
		t.Fatalf("LoadRoot: %v", err)
	}
	comp, err := module.NewComposition(plan, time.Second)
	if err != nil {
		t.Fatalf("NewComposition: %v", err)
	}
	if err := comp.ProvideBuiltIn(di.ClockProvider(nil)); err != nil {
		t.Fatalf("ProvideBuiltIn Clock: %v", err)
	}
	if err := comp.ProvideBuiltIn(di.TimerClockProvider(nil)); err != nil {
		t.Fatalf("ProvideBuiltIn TimerClock: %v", err)
	}
	override := &customFakeClock{Fake: clock.NewFake(time.Date(2088, 7, 7, 0, 0, 0, 0, time.UTC))}
	svcs, err := comp.Services("consumer")
	if err != nil {
		t.Fatalf("Services: %v", err)
	}
	if err := svcs.ReplaceContract(module.Contract[clock.Clock](), func() *customFakeClock { return override }, "override clock for test", module.Singleton()); err != nil {
		t.Fatalf("ReplaceContract: %v", err)
	}
	if err := comp.Replace("consumer", di.TimerClockProvider(override), "override timer clock for test"); err != nil {
		t.Fatalf("Replace low-level TimerClock: %v", err)
	}
	if err := module.AddSingleton(svcs, newClockConsumerSvc); err != nil {
		t.Fatalf("AddSingleton: %v", err)
	}
	comp.Revoke("consumer")

	container, err := comp.Seal(t.Context())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer func() { _ = container.Close(t.Context()) }()

	lr, err := comp.LifecycleResolver("consumer")
	if err != nil {
		t.Fatalf("LifecycleResolver: %v", err)
	}
	svc, err := module.Resolve[*clockConsumerSvc](t.Context(), lr)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := time.Date(2088, 7, 7, 0, 0, 0, 0, time.UTC)
	if !svc.clk.Now().Equal(want) || !svc.tc.Now().Equal(want) {
		t.Fatalf("replaced clocks mismatch: %v / %v", svc.clk.Now(), svc.tc.Now())
	}
	logJoined := strings.Join(comp.ReplacementLog(), "\n")
	if !strings.Contains(logJoined, "override clock for test") || !strings.Contains(logJoined, "override timer clock for test") {
		t.Fatalf("replacement log missing reasons: %s", logJoined)
	}
}
