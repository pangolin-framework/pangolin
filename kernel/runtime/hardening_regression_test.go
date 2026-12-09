package runtime

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

func hardenValidSources() []config.Source {
	return []config.Source{{
		Name: "defaults",
		Values: map[string]string{
			"uow.default_timeout":        "1s",
			"uow.cleanup_timeout":        "1s",
			"uow.hook_timeout":           "1s",
			"uow.max_requires_new_depth": "4",
		},
	}}
}

type hardenRootModA struct {
	order *[]string
	mu    *sync.Mutex
}

func (m *hardenRootModA) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "mod-a", Version: "0.1.0"}
}
func (m *hardenRootModA) Configure(b module.RootBuilder) error {
	return b.Services().Add(func() (*int, func(context.Context) error, error) {
		v := 1
		return &v, func(context.Context) error {
			m.mu.Lock()
			*m.order = append(*m.order, "di-close")
			m.mu.Unlock()
			return nil
		}, nil
	}, module.Singleton())
}
func (m *hardenRootModA) Stop(context.Context, module.Runtime) error {
	m.mu.Lock()
	*m.order = append(*m.order, "stop-a")
	m.mu.Unlock()
	return nil
}

type hardenRootModB struct {
	order *[]string
	mu    *sync.Mutex
	depA  *hardenRootModA
}

func (m *hardenRootModB) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "mod-b", Version: "0.1.0"}
}
func (m *hardenRootModB) DependsOn() []module.Ref {
	return []module.Ref{module.Of[hardenRootModA]()}
}
func (m *hardenRootModB) Stop(context.Context, module.Runtime) error {
	m.mu.Lock()
	*m.order = append(*m.order, "stop-b-panic")
	m.mu.Unlock()
	panic("root-stop-b-panic")
}

type hardenRootModC struct {
	order *[]string
	mu    *sync.Mutex
}

func (m *hardenRootModC) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "mod-c", Version: "0.1.0"}
}
func (m *hardenRootModC) DependsOn() []module.Ref {
	return []module.Ref{module.Of[hardenRootModB]()}
}
func (m *hardenRootModC) Stop(context.Context, module.Runtime) error {
	m.mu.Lock()
	*m.order = append(*m.order, "stop-c")
	m.mu.Unlock()
	return nil
}

func TestCleanupFreshTimeoutForContainerClose(t *testing.T) {
	h, err := New(Options{DrainTimeout: 100 * time.Millisecond, CleanupTimeout: 60 * time.Millisecond}, hardenValidSources())
	if err != nil {
		t.Fatal(err)
	}
	var containerClosed atomic.Bool
	var closeCtxErr atomic.Value
	k := di.NewKey[*int]("resource")
	mods := []module.Module{{
		Name:    "slow-stop",
		Version: "0.1.0",
		Configure: func(b module.Builder) error {
			return b.Provide(di.Provider{
				Key:      k,
				Lifetime: di.Singleton,
				Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
					v := 1
					return &v, func(cctx context.Context) error {
						if cctx.Err() != nil {
							closeCtxErr.Store(cctx.Err())
							return cctx.Err()
						}
						if dl, ok := cctx.Deadline(); !ok || time.Until(dl) <= 0 {
							err := errors.New("expected fresh positive cleanup deadline")
							closeCtxErr.Store(err)
							return err
						}
						containerClosed.Store(true)
						return nil
					}, nil
				},
			})
		},
		Stop: func(ctx context.Context, _ module.Runtime) error {
			// Consume the entire Stop CleanupTimeout budget so ctx expires before container.Close runs.
			<-ctx.Done()
			return nil
		},
	}}
	if err := h.Start(context.Background(), mods); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := h.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed when container.Close needed fresh CleanupTimeout: %v", err)
	}
	if !containerClosed.Load() || closeCtxErr.Load() != nil {
		t.Fatalf("container close did not get fresh CleanupTimeout: closed=%v err=%v", containerClosed.Load(), closeCtxErr.Load())
	}
}

func TestCleanupStopPanicRunsRemainingStopsAndClosesContainer(t *testing.T) {
	t.Run("legacy modules reverse stop and container close run before re-panicking", func(t *testing.T) {
		h, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, hardenValidSources())
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		k := di.NewKey[*int]("db")
		mods := []module.Module{
			{
				Name:    "a",
				Version: "0.1.0",
				Configure: func(b module.Builder) error {
					return b.Provide(di.Provider{
						Key:      k,
						Lifetime: di.Singleton,
						Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
							v := 1
							return &v, func(context.Context) error {
								order = append(order, "di-close")
								return nil
							}, nil
						},
					})
				},
				Stop: func(context.Context, module.Runtime) error {
					order = append(order, "stop-a")
					return nil
				},
			},
			{
				Name:      "b",
				Version:   "0.1.0",
				DependsOn: []module.Dependency{{Name: "a", VersionConstraint: "=0.1.0"}},
				Stop: func(context.Context, module.Runtime) error {
					order = append(order, "stop-b")
					panic("stop-b-panic")
				},
			},
			{
				Name:      "c",
				Version:   "0.1.0",
				DependsOn: []module.Dependency{{Name: "b", VersionConstraint: "=0.1.0"}},
				Stop: func(context.Context, module.Runtime) error {
					order = append(order, "stop-c")
					panic("stop-c-first-panic")
				},
			},
		}
		if err := h.Start(context.Background(), mods); err != nil {
			t.Fatalf("Start: %v", err)
		}
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = h.Stop(context.Background())
		}()
		if recovered != "stop-c-first-panic" {
			t.Fatalf("recovered = %v, want stop-c-first-panic", recovered)
		}
		want := []string{"stop-c", "stop-b", "stop-a", "di-close"}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("cleanup order = %v, want %v", order, want)
		}
	})

	t.Run("root modules reverse stop and container close run before re-panicking", func(t *testing.T) {
		h, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, hardenValidSources())
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var order []string
		modA := &hardenRootModA{order: &order, mu: &mu}
		modB := &hardenRootModB{order: &order, mu: &mu, depA: modA}
		modC := &hardenRootModC{order: &order, mu: &mu}
		if err := StartRoot(context.Background(), h, modA, modB, modC); err != nil {
			t.Fatalf("StartRoot: %v", err)
		}
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = h.Stop(context.Background())
		}()
		if recovered != "root-stop-b-panic" {
			t.Fatalf("recovered = %v, want root-stop-b-panic", recovered)
		}
		want := []string{"stop-c", "stop-b-panic", "stop-a", "di-close"}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("root cleanup order = %v, want %v", order, want)
		}
	})
}

type typedNilCtx struct{ context.Context }

func TestWorkGroupDrainNilAndTypedNilParticipant(t *testing.T) {
	// Typed-nil Participant rejected by runtime.New.
	var typedNilWG *WorkGroup
	if _, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, nil, typedNilWG); err == nil {
		t.Fatal("runtime.New accepted typed-nil Participant")
	}

	// WorkGroup.Drain(nil) and Drain(typedNilCtx) return error without panicking.
	wg := NewWorkGroup()
	if err := wg.Drain(nil); err == nil {
		t.Fatal("Drain(nil) expected error")
	}
	var tnCtx *typedNilCtx
	if err := wg.Drain(tnCtx); err == nil {
		t.Fatal("Drain(typedNilCtx) expected error")
	}
	if _, _, err := wg.Enter(tnCtx); err == nil {
		t.Fatal("Enter(typedNilCtx) expected error")
	}

	// Host.Stop(typedNilCtx) returns error without panicking.
	h, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, hardenValidSources())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Stop(tnCtx); err == nil {
		t.Fatal("Stop(typedNilCtx) expected error")
	}
}

func TestWorkGroupConcurrentEnterDrainCancel(t *testing.T) {
	g := NewWorkGroup()
	var workers sync.WaitGroup
	entered := make(chan struct{}, 16)
	for i := 0; i < 16; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			workCtx, done, err := g.Enter(context.Background())
			if err != nil {
				return
			}
			entered <- struct{}{}
			defer done()
			select {
			case <-workCtx.Done():
			case <-time.After(10 * time.Millisecond):
			}
		}()
	}
	<-entered
	if err := g.Quiesce(context.Background()); err != nil {
		t.Fatal(err)
	}
	g.Cancel()
	if err := g.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	workers.Wait()
	if _, _, err := g.Enter(context.Background()); err == nil {
		t.Fatal("Enter must fail after Quiesce")
	}
}
