package runtime_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

func defaultRuntimeSources() []config.Source {
	vals := map[string]string{
		"app.name":                   "uc-runtime",
		"app.env":                    "test",
		"http.listen_addr":           ":0",
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "2s",
		"uow.max_requires_new_depth": "4",
		"database.driver":            "sqlite",
		"observability.log_level":    "info",
	}
	for _, r := range config.StartupRules() {
		if !r.Required {
			continue
		}
		if _, ok := vals[r.Key]; !ok {
			vals[r.Key] = "default"
		}
	}
	return []config.Source{{
		Name:   "defaults",
		Values: vals,
	}}
}

func TestUC_RUN_01_PartialStartFailureCleanupAndReverseStop(t *testing.T) {
	t.Run("happy-partial-start-cleans-up-self-and-stops-started-in-reverse", func(t *testing.T) {
		var events []string
		errBoom := errors.New("mod3-start-boom")

		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultRuntimeSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}

		mods := []module.Module{
			{
				Name:    "m1",
				Version: "0.1.0",
				Start:   func(context.Context, module.Runtime) error { events = append(events, "start:m1"); return nil },
				Stop:    func(context.Context, module.Runtime) error { events = append(events, "stop:m1"); return nil },
			},
			{
				Name:      "m2",
				Version:   "0.1.0",
				DependsOn: []module.Dependency{{Name: "m1", VersionConstraint: "=0.1.0"}},
				Start:     func(context.Context, module.Runtime) error { events = append(events, "start:m2"); return nil },
				Stop:      func(context.Context, module.Runtime) error { events = append(events, "stop:m2"); return nil },
			},
			{
				Name:      "m3",
				Version:   "0.1.0",
				DependsOn: []module.Dependency{{Name: "m2", VersionConstraint: "=0.1.0"}},
				Start: func(context.Context, module.Runtime) error {
					events = append(events, "start:m3:acquire")
					events = append(events, "start:m3:self-cleanup")
					return errBoom
				},
				Stop: func(context.Context, module.Runtime) error {
					events = append(events, "stop:m3-should-not-run")
					return nil
				},
			},
		}

		startErr := host.Start(context.Background(), mods)
		if !errors.Is(startErr, errBoom) {
			t.Fatalf("Start err = %v, want errors.Is errBoom", startErr)
		}
		if host.Ready() {
			t.Fatal("host.Ready() must be false after partial Start failure")
		}
		want := []string{"start:m1", "start:m2", "start:m3:acquire", "start:m3:self-cleanup", "stop:m2", "stop:m1"}
		if !reflect.DeepEqual(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
	})

	t.Run("negative-restart-after-failed-start-rejected", func(t *testing.T) {
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultRuntimeSources())
		_ = host.Start(context.Background(), []module.Module{{
			Name:    "fail",
			Version: "0.1.0",
			Start:   func(context.Context, module.Runtime) error { return errors.New("boom") },
		}})
		if err := host.Start(context.Background(), []module.Module{{Name: "ok", Version: "0.1.0"}}); err == nil {
			t.Fatal("expected one-shot host to reject second Start after failure")
		}
	})

	t.Run("boundary-first-module-start-failure-no-stop-called", func(t *testing.T) {
		var stopCalled atomic.Bool
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultRuntimeSources())
		err := host.Start(context.Background(), []module.Module{{
			Name:    "first",
			Version: "0.1.0",
			Start:   func(context.Context, module.Runtime) error { return errors.New("first-fail") },
			Stop:    func(context.Context, module.Runtime) error { stopCalled.Store(true); return nil },
		}})
		if err == nil {
			t.Fatal("expected Start error")
		}
		if stopCalled.Load() || host.Ready() {
			t.Fatalf("stopCalled=%v ready=%v, want false/false", stopCalled.Load(), host.Ready())
		}
	})
}

type spyParticipant struct {
	mu           sync.Mutex
	trace        []string
	wg           *runtime.WorkGroup
	quiesceOnce  atomic.Int64
	drainOnce    atomic.Int64
	cancelOnce   atomic.Int64
	hostReadyFn  func() bool
	onDrainStart func()
}

func (p *spyParticipant) record(ev string) {
	p.mu.Lock()
	p.trace = append(p.trace, ev)
	p.mu.Unlock()
}

func (p *spyParticipant) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.trace))
	copy(out, p.trace)
	return out
}

func (p *spyParticipant) Quiesce(ctx context.Context) error {
	p.quiesceOnce.Add(1)
	ready := false
	if p.hostReadyFn != nil {
		ready = p.hostReadyFn()
	}
	if ready {
		p.record("quiesce-while-still-ready!")
	} else {
		p.record("quiesce")
	}
	return p.wg.Quiesce(ctx)
}

func (p *spyParticipant) Drain(ctx context.Context) error {
	p.drainOnce.Add(1)
	p.record("drain-start")
	if p.onDrainStart != nil {
		p.onDrainStart()
	}
	err := p.wg.Drain(ctx)
	p.record("drain-end")
	return err
}

func (p *spyParticipant) Cancel() {
	p.cancelOnce.Add(1)
	p.record("cancel")
	p.wg.Cancel()
}

func TestUC_RUN_02_GracefulShutdownOrder(t *testing.T) {
	t.Run("happy-ready-false-quiesce-drain-cancel-reverse-stop", func(t *testing.T) {
		wg := runtime.NewWorkGroup()
		var host runtime.Host
		drainEntered := make(chan struct{})
		var drainSignal sync.Once
		part := &spyParticipant{
			wg:           wg,
			hostReadyFn:  func() bool { return host.Ready() },
			onDrainStart: func() { drainSignal.Do(func() { close(drainEntered) }) },
		}

		var stopCountA, stopCountB atomic.Int64
		var err error
		host, err = runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultRuntimeSources(), part)
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}

		mods := []module.Module{
			{
				Name:    "mod-a",
				Version: "0.1.0",
				Stop: func(context.Context, module.Runtime) error {
					stopCountA.Add(1)
					part.record("stop:mod-a")
					return nil
				},
			},
			{
				Name:      "mod-b",
				Version:   "0.1.0",
				DependsOn: []module.Dependency{{Name: "mod-a", VersionConstraint: "=0.1.0"}},
				Stop: func(context.Context, module.Runtime) error {
					stopCountB.Add(1)
					part.record("stop:mod-b")
					return nil
				},
			},
		}

		if err := host.Start(context.Background(), mods); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !host.Ready() {
			t.Fatal("expected Ready=true")
		}

		// Simulate an admitted request releasing before drain timeout.
		_, done, err := wg.Enter(context.Background())
		if err != nil {
			t.Fatalf("wg.Enter: %v", err)
		}
		go func() {
			<-drainEntered
			part.record("work-done")
			done()
		}()

		if err := host.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if host.Ready() {
			t.Fatal("expected Ready=false after Stop")
		}
		// New work rejected after quiesce/stop.
		if _, _, err := wg.Enter(context.Background()); err == nil {
			t.Fatal("expected WorkGroup.Enter to fail after Quiesce")
		}

		// Second Stop is idempotent and does not close resources twice.
		if err := host.Stop(context.Background()); err != nil {
			t.Fatalf("second Stop: %v", err)
		}
		if stopCountA.Load() != 1 || stopCountB.Load() != 1 {
			t.Fatalf("stop counts A=%d B=%d, want 1 each", stopCountA.Load(), stopCountB.Load())
		}

		wantPrefix := []string{"quiesce", "drain-start", "work-done", "drain-end", "stop:mod-b", "stop:mod-a"}
		if got := part.snapshot(); !reflect.DeepEqual(got, wantPrefix) {
			t.Fatalf("shutdown trace = %v, want %v", got, wantPrefix)
		}
	})

	t.Run("negative-workgroup-rejects-enter-after-quiesce", func(t *testing.T) {
		wg := runtime.NewWorkGroup()
		_ = wg.Quiesce(context.Background())
		if _, _, err := wg.Enter(context.Background()); err == nil {
			t.Fatal("expected WorkGroup.Enter to fail after Quiesce")
		}
	})

	t.Run("boundary-stop-before-start-is-safe-noop", func(t *testing.T) {
		host, err := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultRuntimeSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		if err := host.Stop(context.Background()); err != nil {
			t.Fatalf("Stop before Start returned error: %v", err)
		}
	})
}

func TestUC_RUN_03_DrainTimeoutCancelsWorkAndReturnsBounded(t *testing.T) {
	t.Run("boundary-hung-work-gets-canceled-and-stop-returns-bounded", func(t *testing.T) {
		wg := runtime.NewWorkGroup()
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   60 * time.Millisecond,
			CleanupTimeout: 100 * time.Millisecond,
		}, defaultRuntimeSources(), &spyParticipant{wg: wg})
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}

		var stopped atomic.Bool
		if err := host.Start(context.Background(), []module.Module{{
			Name:    "svc",
			Version: "0.1.0",
			Stop:    func(context.Context, module.Runtime) error { stopped.Store(true); return nil },
		}}); err != nil {
			t.Fatalf("Start: %v", err)
		}

		workCtx, done, err := wg.Enter(context.Background())
		if err != nil {
			t.Fatalf("wg.Enter: %v", err)
		}
		workCanceled := make(chan struct{})
		go func() {
			<-workCtx.Done()
			close(workCanceled)
			done()
		}()

		start := time.Now()
		stopErr := host.Stop(context.Background())
		elapsed := time.Since(start)
		if stopErr == nil {
			t.Fatal("expected Stop to return drain timeout error when work exceeds DrainTimeout")
		}
		select {
		case <-workCanceled:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("hung work context was not canceled after DrainTimeout")
		}
		if !stopped.Load() {
			t.Fatal("expected module Stop to still run after DrainTimeout")
		}
		if elapsed > 600*time.Millisecond {
			t.Fatalf("Stop took %v, expected bounded return", elapsed)
		}
	})

	t.Run("happy-work-completing-within-drain-not-canceled", func(t *testing.T) {
		wg := runtime.NewWorkGroup()
		drainEntered := make(chan struct{})
		var drainSignal sync.Once
		host, _ := runtime.New(runtime.Options{
			DrainTimeout:   500 * time.Millisecond,
			CleanupTimeout: 200 * time.Millisecond,
		}, defaultRuntimeSources(), &spyParticipant{
			wg:           wg,
			onDrainStart: func() { drainSignal.Do(func() { close(drainEntered) }) },
		})
		_ = host.Start(context.Background(), []module.Module{{Name: "svc", Version: "0.1.0"}})

		workCtx, done, _ := wg.Enter(context.Background())
		go func() {
			<-drainEntered
			if workCtx.Err() == nil {
				done()
			}
		}()
		if err := host.Stop(context.Background()); err != nil {
			t.Fatalf("Stop returned unexpected error: %v", err)
		}
	})

	t.Run("negative-nonpositive-drain-timeout-rejected", func(t *testing.T) {
		if _, err := runtime.New(runtime.Options{DrainTimeout: 0, CleanupTimeout: time.Second}, defaultRuntimeSources()); err == nil {
			t.Fatal("expected runtime.New with DrainTimeout=0 to fail")
		}
	})
}

type trackingParticipant struct {
	quiesced atomic.Bool
	drained  atomic.Bool
	canceled atomic.Bool
}

func (p *trackingParticipant) Quiesce(context.Context) error { p.quiesced.Store(true); return nil }
func (p *trackingParticipant) Drain(context.Context) error   { p.drained.Store(true); return nil }
func (p *trackingParticipant) Cancel()                       { p.canceled.Store(true) }

func TestUC_RUN_04_StartFailureReclaimsStartedParticipantsAndModules(t *testing.T) {
	errPartBoom := errors.New("start-failed")

	t.Run("negative-start-failure-reclaims-started-modules-and-drains-participants", func(t *testing.T) {
		p := &trackingParticipant{}
		var m1Stopped atomic.Bool
		host, err := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultRuntimeSources(), p)
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		startErr := host.Start(context.Background(), []module.Module{
			{
				Name: "m1", Version: "0.1.0",
				Start: func(context.Context, module.Runtime) error { return nil },
				Stop:  func(context.Context, module.Runtime) error { m1Stopped.Store(true); return nil },
			},
			{
				Name: "m2", Version: "0.1.0",
				Start: func(context.Context, module.Runtime) error { return errPartBoom },
			},
		})
		if !errors.Is(startErr, errPartBoom) {
			t.Fatalf("Start err = %v, want errPartBoom", startErr)
		}
		if host.Ready() || !m1Stopped.Load() || !p.quiesced.Load() || !p.drained.Load() {
			t.Fatalf("reclaim incomplete: ready=%v m1Stopped=%v quiesced=%v drained=%v", host.Ready(), m1Stopped.Load(), p.quiesced.Load(), p.drained.Load())
		}
	})

	t.Run("happy-clean-start-keeps-ready-and-stop-drains-participant", func(t *testing.T) {
		p := &trackingParticipant{}
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultRuntimeSources(), p)
		if err := host.Start(context.Background(), []module.Module{{Name: "ok", Version: "0.1.0"}}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !host.Ready() {
			t.Fatal("expected Ready() == true")
		}
		if err := host.Stop(context.Background()); err != nil || !p.quiesced.Load() || !p.drained.Load() {
			t.Fatalf("Stop = %v quiesced=%v drained=%v", err, p.quiesced.Load(), p.drained.Load())
		}
	})

	t.Run("boundary-nil-participant-handled-safely-or-rejected", func(t *testing.T) {
		if _, err := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultRuntimeSources(), nil); err == nil {
			t.Log("runtime.New ignores nil participant")
		}
	})
}

func TestUC_RUN_05_StartupCheckFailurePreventsReadyAndModuleStart(t *testing.T) {
	errCheck := errors.New("schema-incompatible")

	t.Run("negative-startup-check-failure-leaves-not-ready-and-never-starts-modules", func(t *testing.T) {
		var modStarted atomic.Bool
		p := &trackingParticipant{}
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
			StartupChecks: []func(context.Context, module.Runtime) error{
				func(context.Context, module.Runtime) error { return errCheck },
			},
		}, defaultRuntimeSources(), p)
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		startErr := host.Start(context.Background(), []module.Module{
			{
				Name: "m1", Version: "0.1.0",
				Start: func(context.Context, module.Runtime) error { modStarted.Store(true); return nil },
			},
		})
		if !errors.Is(startErr, errCheck) {
			t.Fatalf("Start err = %v, want errCheck", startErr)
		}
		if host.Ready() || modStarted.Load() {
			t.Fatalf("ready=%v modStarted=%v, want false/false", host.Ready(), modStarted.Load())
		}
	})

	t.Run("happy-passing-startup-check-proceeds-to-ready", func(t *testing.T) {
		var checked, started atomic.Bool
		host, _ := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
			StartupChecks: []func(context.Context, module.Runtime) error{
				func(context.Context, module.Runtime) error { checked.Store(true); return nil },
			},
		}, defaultRuntimeSources())
		if err := host.Start(context.Background(), []module.Module{
			{Name: "m1", Version: "0.1.0", Start: func(context.Context, module.Runtime) error { started.Store(true); return nil }},
		}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !checked.Load() || !started.Load() || !host.Ready() {
			t.Fatalf("checked=%v started=%v ready=%v", checked.Load(), started.Load(), host.Ready())
		}
		_ = host.Stop(context.Background())
	})

	t.Run("boundary-nil-startup-check-ignored-or-rejected", func(t *testing.T) {
		host, err := runtime.New(runtime.Options{
			DrainTimeout: time.Second, CleanupTimeout: time.Second,
			StartupChecks: []func(context.Context, module.Runtime) error{nil},
		}, defaultRuntimeSources())
		if err == nil {
			err = host.Start(context.Background(), []module.Module{{Name: "m1", Version: "0.1.0"}})
			if err == nil {
				_ = host.Stop(context.Background())
			}
		}
	})
}
