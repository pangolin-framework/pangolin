package local_test

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type evtA struct{ ID string }
type evtB struct{ ID string }

func newLocalMgr(t *testing.T, env *ucharness.Env, limits local.Limits, handlers ...local.Handler) (uow.UnitOfWorkManager, *local.Bus) {
	t.Helper()
	bus, err := local.NewBus(limits, handlers...)
	if err != nil {
		t.Fatalf("local.NewBus: %v", err)
	}
	res := &eventsdb.Resource{Base: env.Resource, Local: bus}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return mgr, bus
}

func TestUC_LEV_01_PriorityRegistrationOrderAndFIFO(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "lev_01")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-priority-then-registration-order-and-fifo-children", func(t *testing.T) {
		var order []string
		var bus *local.Bus
		var mgr uow.UnitOfWorkManager
		mgr, bus = newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 32, MaxDispatchDepth: 8},
			local.Handler{
				Event:    evtA{},
				Priority: 10,
				Handle: func(ctx context.Context, e any) error {
					order = append(order, "A:p10-first:"+e.(evtA).ID)
					return bus.Enqueue(ctx, evtB{ID: "from-" + e.(evtA).ID})
				},
			},
			local.Handler{
				Event:    evtA{},
				Priority: 5, // lower number runs first (higher priority)
				Handle: func(_ context.Context, e any) error {
					order = append(order, "A:p5-high:"+e.(evtA).ID)
					return nil
				},
			},
			local.Handler{
				Event:    evtA{},
				Priority: 10, // same priority -> registration order after p10-first
				Handle: func(_ context.Context, e any) error {
					order = append(order, "A:p10-second:"+e.(evtA).ID)
					return nil
				},
			},
			local.Handler{
				Event:    evtB{},
				Priority: 1,
				Handle: func(_ context.Context, e any) error {
					order = append(order, "B:"+e.(evtB).ID)
					return nil
				},
			},
		)

		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if err := bus.Enqueue(work, evtA{ID: "1"}); err != nil {
				return err
			}
			return bus.Enqueue(work, evtA{ID: "2"})
		})
		if err != nil {
			t.Fatalf("Within: %v", err)
		}
		want := []string{
			"A:p5-high:1", "A:p10-first:1", "A:p10-second:1",
			"A:p5-high:2", "A:p10-first:2", "A:p10-second:2",
			"B:from-1", "B:from-2",
		}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("dispatch order = %v, want %v", order, want)
		}
	})

	t.Run("negative-nil-event-or-nil-handler-rejected", func(t *testing.T) {
		if _, err := local.NewBus(local.Limits{MaxEventsPerUOW: 4, MaxDispatchDepth: 2}, local.Handler{Event: nil}); err == nil {
			t.Fatal("expected NewBus with nil event/handler to fail")
		}
		mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 4, MaxDispatchDepth: 2})
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return bus.Enqueue(work, nil)
		})
		if err == nil {
			t.Fatal("expected Enqueue(nil) to fail")
		}
	})

	t.Run("boundary-unregistered-event-type-drains-as-noop", func(t *testing.T) {
		mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 4, MaxDispatchDepth: 2})
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return bus.Enqueue(work, evtB{ID: "unhandled"})
		})
		if err != nil {
			t.Fatalf("unhandled event err = %v, want nil", err)
		}
	})
}

func TestUC_LEV_02_HandlerMutationsAtomicWithTransaction(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "lev_02")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("happy-handler-write-commits-with-main-tx", func(t *testing.T) {
		mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4}, local.Handler{
			Event: evtA{},
			Handle: func(hCtx context.Context, e any) error {
				_, err := seqStore.Next(hCtx, "lev-handler-"+e.(evtA).ID, "2026")
				return err
			},
		})
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if _, err := seqStore.Next(work, "lev-main-ok", "2026"); err != nil {
				return err
			}
			return bus.Enqueue(work, evtA{ID: "ok"})
		})
		if err != nil {
			t.Fatalf("Within: %v", err)
		}
		if env.Observer.Count(t, seqTbl, "name='lev-main-ok'") != 1 || env.Observer.Count(t, seqTbl, "name='lev-handler-ok'") != 1 {
			t.Fatal("expected both main and handler writes persisted")
		}
	})

	t.Run("negative-handler-error-rolls-back-main-and-prior-handler-writes", func(t *testing.T) {
		errBoom := errors.New("handler-boom")
		mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4},
			local.Handler{
				Event:    evtA{},
				Priority: 1,
				Handle: func(hCtx context.Context, _ any) error {
					_, err := seqStore.Next(hCtx, "lev-handler-before-fail", "2026")
					return err
				},
			},
			local.Handler{
				Event:    evtA{},
				Priority: 2,
				Handle: func(context.Context, any) error {
					return errBoom
				},
			},
		)
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if _, err := seqStore.Next(work, "lev-main-rb", "2026"); err != nil {
				return err
			}
			return bus.Enqueue(work, evtA{ID: "fail"})
		})
		if !errors.Is(err, errBoom) {
			t.Fatalf("err = %v, want errBoom", err)
		}
		if env.Observer.Count(t, seqTbl, "name IN ('lev-main-rb','lev-handler-before-fail')") != 0 {
			t.Fatal("handler error left residue in DB")
		}
	})

	t.Run("boundary-outer-error-prevents-handler-execution", func(t *testing.T) {
		var ran bool
		mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4}, local.Handler{
			Event:  evtA{},
			Handle: func(context.Context, any) error { ran = true; return nil },
		})
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_ = bus.Enqueue(work, evtA{ID: "never"})
			return errors.New("outer-fail")
		})
		if ran {
			t.Fatal("handler must not execute when UOW callback returns error")
		}
	})
}

func TestUC_LEV_03_EventAndDepthLimitsEnforcedWithRollback(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "lev_03")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("negative-exceeding-MaxEventsPerUOW-returns-ErrEventLimit-and-rolls-back", func(t *testing.T) {
		mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 2, MaxDispatchDepth: 5})
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = seqStore.Next(work, "limit-ev-rb", "2026")
			_ = bus.Enqueue(work, evtA{ID: "1"})
			_ = bus.Enqueue(work, evtA{ID: "2"})
			return bus.Enqueue(work, evtA{ID: "3"})
		})
		if !errors.Is(err, local.ErrEventLimit) {
			t.Fatalf("err = %v, want ErrEventLimit", err)
		}
		if env.Observer.Count(t, seqTbl, "name='limit-ev-rb'") != 0 {
			t.Fatal("expected rollback on ErrEventLimit")
		}
	})

	t.Run("negative-exceeding-MaxDispatchDepth-returns-ErrDepthLimit-and-rolls-back", func(t *testing.T) {
		var bus *local.Bus
		var mgr uow.UnitOfWorkManager
		mgr, bus = newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 20, MaxDispatchDepth: 2}, local.Handler{
			Event: evtA{},
			Handle: func(hCtx context.Context, _ any) error {
				return bus.Enqueue(hCtx, evtA{ID: "recurse"})
			},
		})
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = seqStore.Next(work, "limit-depth-rb", "2026")
			return bus.Enqueue(work, evtA{ID: "seed"})
		})
		if !errors.Is(err, local.ErrDepthLimit) {
			t.Fatalf("err = %v, want ErrDepthLimit", err)
		}
		if env.Observer.Count(t, seqTbl, "name='limit-depth-rb'") != 0 {
			t.Fatal("expected rollback on ErrDepthLimit")
		}
	})

	t.Run("happy-exact-limit-and-depth-commits", func(t *testing.T) {
		var bus *local.Bus
		var mgr uow.UnitOfWorkManager
		mgr, bus = newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 2, MaxDispatchDepth: 2}, local.Handler{
			Event: evtA{},
			Handle: func(hCtx context.Context, _ any) error {
				return bus.Enqueue(hCtx, evtB{ID: "depth-2"})
			},
		})
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = seqStore.Next(work, "limit-exact-ok", "2026")
			return bus.Enqueue(work, evtA{ID: "depth-1"})
		})
		if err != nil {
			t.Fatalf("exact limit Within err = %v", err)
		}
		if env.Observer.Count(t, seqTbl, "name='limit-exact-ok'") != 1 {
			t.Fatal("expected committed row at exact limit")
		}
	})
}

func TestUC_LEV_04_PublishOutsideUOWReturnsErrQueueRequired(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "lev_04")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	var ran atomic.Bool
	mgr, bus := newLocalMgr(t, env, local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4}, local.Handler{
		Event: evtA{},
		Handle: func(context.Context, any) error {
			ran.Store(true)
			return nil
		},
	})

	t.Run("negative-enqueue-outside-uow-rejected-and-unattached-uow-returns-ErrQueueRequired", func(t *testing.T) {
		ran.Store(false)
		if err := bus.Enqueue(ctx, evtA{ID: "outside"}); !errors.Is(err, uow.ErrRequired) {
			t.Fatalf("Enqueue outside UOW err = %v, want uow.ErrRequired", err)
		}
		plainMgr := env.NewUOW()
		if err := plainMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return bus.Enqueue(work, evtA{ID: "no-queue"})
		}); !errors.Is(err, local.ErrQueueRequired) {
			t.Fatalf("Enqueue in UOW without attached local queue err = %v, want local.ErrQueueRequired", err)
		}
		if ran.Load() {
			t.Fatal("handler must not execute when queue missing")
		}
	})

	t.Run("negative-enqueue-with-closed-uow-ctx-rejected", func(t *testing.T) {
		var captured context.Context
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			captured = work
			return nil
		})
		if err := bus.Enqueue(captured, evtA{ID: "stale"}); err == nil {
			t.Fatal("expected Enqueue on closed UOW ctx to fail")
		}
	})

	t.Run("happy-enqueue-inside-uow-dispatches-once", func(t *testing.T) {
		ran.Store(false)
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return bus.Enqueue(work, evtA{ID: "inside"})
		}); err != nil {
			t.Fatalf("Within: %v", err)
		}
		if !ran.Load() {
			t.Fatal("expected local handler to execute on UOW completion")
		}
	})
}
