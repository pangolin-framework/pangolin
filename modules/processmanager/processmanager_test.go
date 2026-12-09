package processmanager_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "saga-worker"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type fakeOutbox struct{ events []any }

func (f *fakeOutbox) Publish(_ context.Context, ev any) error {
	f.events = append(f.events, ev)
	return nil
}

type fakeTimeouts struct {
	scheduled []jobs.Job
	cancelled []string
}

func (f *fakeTimeouts) ScheduleTimeout(_ context.Context, j jobs.Job) error {
	f.scheduled = append(f.scheduled, j)
	return nil
}
func (f *fakeTimeouts) CancelTimeout(_ context.Context, jobID string) error {
	f.cancelled = append(f.cancelled, jobID)
	return nil
}

func openPM(t *testing.T) (*pmdb.Store, uow.UnitOfWorkManager, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pm.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"pm": pmdb.MigrationsFor(d.Engine)}), 4800012, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "pm", Directory: "pm"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	st, _ := pmdb.NewStore(res.Pool(), d)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	return st, mgr, func() { _ = res.Pool().Close() }
}

func TestSagaLifecycleOutboxTimeoutTokensAndCompensation(t *testing.T) {
	if processmanager.ErrConflict.Code() != "PROCESSMANAGER_CONFLICT" || processmanager.ErrConflict.HTTPStatus() != 409 {
		t.Fatal("err meta")
	}
	if _, err := processmanager.NewRunner(nil); !errors.Is(err, processmanager.ErrInvalid) {
		t.Fatal(err)
	}
	for _, bad := range []*processmanager.Definition{
		nil,
		processmanager.NewDefinition("", "init"),
		processmanager.NewDefinition("s", "init").OnEvent("e", nil),
	} {
		if err := bad.Validate(); !errors.Is(err, processmanager.ErrInvalid) {
			t.Fatal(err)
		}
	}

	st, mgr, cleanup := openPM(t)
	defer cleanup()

	ob := &fakeOutbox{}
	to := &fakeTimeouts{}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	runner, err := processmanager.NewRunner(st,
		processmanager.WithOutbox(ob),
		processmanager.WithTimeoutScheduler(to),
		processmanager.WithClock(clock.Func(func() time.Time { return now })),
	)
	if err != nil {
		t.Fatal(err)
	}

	type orderState struct {
		OrderID string `json:"order_id"`
		Paid    bool   `json:"paid"`
	}
	var compLog []string

	def := processmanager.NewDefinition("order_fulfillment", "pending").
		CorrelateBy("order.created", func(env distributed.Envelope) (string, error) {
			var p struct {
				OrderID string `json:"order_id"`
			}
			if err := json.Unmarshal(env.Payload, &p); err != nil {
				return "", err
			}
			return p.OrderID, nil
		}).
		OnStartEvent("order.created", func(_ context.Context, sc *processmanager.SagaContext, env distributed.Envelope) error {
			sc.SetState("awaiting_payment")
			sc.RecordStep("reserve_inventory")
			if err := sc.SetData(orderState{OrderID: sc.CorrelationID()}); err != nil {
				return err
			}
			if _, err := sc.ScheduleTimeout(5 * time.Minute); err != nil {
				return err
			}
			return sc.Publish(map[string]string{"cmd": "charge_payment", "order": sc.CorrelationID()})
		}).
		OnEvent("payment.extended", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			// Reschedule timeout -> supersedes old timeout token!
			_, err := sc.ScheduleTimeout(10 * time.Minute)
			return err
		}).
		OnEvent("payment.succeeded", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			var s orderState
			_ = sc.DecodeData(&s)
			s.Paid = true
			_ = sc.SetData(s)
			sc.SetState("completed")
			sc.Complete()
			return sc.Publish(map[string]string{"cmd": "ship_order", "order": sc.CorrelationID()})
		}).
		OnEvent("payment.failed", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.SetState("compensated")
			sc.TriggerCompensation("payment failed")
			return nil
		}).
		OnTimeout(func(_ context.Context, sc *processmanager.SagaContext) error {
			sc.SetState("timed_out")
			sc.TriggerCompensation("payment timeout")
			return nil
		}).
		Compensate("reserve_inventory", func(_ context.Context, sc *processmanager.SagaContext) error {
			compLog = append(compLog, "release:"+sc.CorrelationID()+":"+sc.TenantID())
			return sc.Publish(map[string]string{"cmd": "release_inventory", "order": sc.CorrelationID()})
		})

	if err := runner.Register(def); err != nil {
		t.Fatal(err)
	}
	if err := runner.Register(def); !errors.Is(err, processmanager.ErrConflict) {
		t.Fatal("expected duplicate conflict")
	}

	ctxT1 := scopedCtx(t, "t1")

	// Boundary checks outside UOW & tenant mismatch.
	if err := runner.HandleInboxEvent(nil, distributed.Envelope{}); !errors.Is(err, processmanager.ErrBoundary) {
		t.Fatal(err)
	}
	if err := runner.HandleInboxEvent(ctxT1, distributed.Envelope{}); !errors.Is(err, processmanager.ErrBoundary) {
		t.Fatal(err)
	}

	// Flow 1: Start -> Reschedule timeout -> Stale timeout ignored -> Active timeout fires & compensates!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		// Cross-tenant envelope rejected fail-closed!
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t2", Type: "order.created"}); !errors.Is(err, processmanager.ErrTenantMismatch) {
			t.Fatalf("expected ErrTenantMismatch, got %v", err)
		}
		// Non-start event for missing correlation is ignored safely.
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "payment.succeeded", CorrelationID: "ghost"}); err != nil {
			return err
		}
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "order.created", Payload: json.RawMessage(`{"order_id":"ord-1"}`),
		})
	}); err != nil {
		t.Fatal(err)
	}
	if len(to.scheduled) != 1 || len(ob.events) != 1 {
		t.Fatalf("scheduled=%d outbox=%d", len(to.scheduled), len(ob.events))
	}
	firstToken := to.scheduled[0].ID

	// Reschedule timeout -> cancels firstToken and generates secondToken!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "payment.extended", CorrelationID: "ord-1",
		})
	}); err != nil {
		t.Fatal(err)
	}
	secondToken := to.scheduled[1].ID
	if len(to.cancelled) != 1 || to.cancelled[0] != firstToken || secondToken == firstToken {
		t.Fatalf("expected firstToken cancelled and replaced, got %v %s", to.cancelled, secondToken)
	}

	// Stale firstToken delivery MUST be ignored (effectively-once)!
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		fired, err := runner.HandleTimeout(uctx, "order_fulfillment", "ord-1", firstToken)
		if err != nil || fired {
			t.Fatalf("stale timeout fired=%v err=%v", fired, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Valid secondToken delivered via platform/jobs.Definition triggers OnTimeout + reverse Compensate!
	jobDef := runner.TimeoutJobDefinition(mgr)
	if err := jobDef.Validate(to.scheduled[1].Payload); err != nil {
		t.Fatal(err)
	}
	if err := jobDef.Validate(json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected invalid payload")
	}
	if err := jobDef.Handle(ctxT1, to.scheduled[1]); err != nil {
		t.Fatal(err)
	}
	inst1, err := runner.Get(ctxT1, "order_fulfillment", "ord-1")
	if err != nil || inst1.State != "timed_out" || !inst1.Completed || !inst1.Failed || inst1.TimeoutToken != "" || len(compLog) != 1 {
		t.Fatalf("after timeout: %+v comp=%v err=%v", inst1, compLog, err)
	}

	// Re-delivering secondToken is now a safe no-op!
	if err := jobDef.Handle(ctxT1, to.scheduled[1]); err != nil {
		t.Fatal(err)
	}

	// Flow 2: Happy completion + duplicate event ignored + compensation via event.
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "order.created", Payload: json.RawMessage(`{"order_id":"ord-2"}`),
		}); err != nil {
			return err
		}
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "payment.succeeded", CorrelationID: "ord-2",
		}); err != nil {
			return err
		}
		// Event arriving after completion is ignored.
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "payment.failed", CorrelationID: "ord-2",
		})
	}); err != nil {
		t.Fatal(err)
	}
	inst2, err := runner.Get(ctxT1, "order_fulfillment", "ord-2")
	if err != nil || !inst2.Completed || inst2.Failed || inst2.State != "completed" {
		t.Fatalf("inst2: %+v %v", inst2, err)
	}

	// Flow 3: Direct event-triggered compensation.
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		_ = runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "order.created", Payload: json.RawMessage(`{"order_id":"ord-3"}`),
		})
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", Type: "payment.failed", CorrelationID: "ord-3",
		})
	}); err != nil {
		t.Fatal(err)
	}
	inst3, _ := runner.Get(ctxT1, "order_fulfillment", "ord-3")
	if !inst3.Failed || inst3.State != "compensated" || len(compLog) != 2 {
		t.Fatalf("inst3: %+v comp=%v", inst3, compLog)
	}

	// Additional error paths: missing correlation, unknown processType, unscoped Get, missing Get, bad timeout args.
	if _, err := runner.Get(nil, "a", "b"); !errors.Is(err, processmanager.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := runner.Get(context.Background(), "a", "b"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := runner.Get(ctxT1, "order_fulfillment", "missing"); !errors.Is(err, processmanager.ErrNotFound) {
		t.Fatal(err)
	}
	_ = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runner.HandleTimeout(uctx, "", "", ""); !errors.Is(err, processmanager.ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := runner.HandleTimeout(uctx, "missing", "c", "j"); !errors.Is(err, processmanager.ErrNotFound) {
			t.Fatal(err)
		}
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "payment.succeeded", CorrelationID: ""}); !errors.Is(err, processmanager.ErrInvalid) {
			t.Fatal(err)
		}
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "order.created", Payload: json.RawMessage(`{bad`)}); err == nil {
			t.Fatal("expected correlator error")
		}
		return nil
	})
	if _, err := runner.HandleTimeout(ctxT1, "order_fulfillment", "ord-1", "tok"); !errors.Is(err, processmanager.ErrBoundary) {
		t.Fatal(err)
	}

	// Runner without outbox/timeouts exercises nil guard branches + SagaContext helpers.
	plainRunner, _ := processmanager.NewRunner(st)
	_ = plainRunner.Register(processmanager.NewDefinition("plain", "s0").
		OnStartEvent("go", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			_ = sc.State()
			_ = sc.Data()
			_ = sc.TimeoutToken()
			if err := sc.Publish("x"); !errors.Is(err, processmanager.ErrInvalid) {
				t.Fatal(err)
			}
			if _, err := sc.ScheduleTimeout(0); !errors.Is(err, processmanager.ErrInvalid) {
				t.Fatal(err)
			}
			if _, err := sc.ScheduleTimeout(time.Second); !errors.Is(err, processmanager.ErrInvalid) {
				t.Fatal(err)
			}
			if err := sc.SetData(make(chan int)); err == nil {
				t.Fatal("expected marshal error")
			}
			return nil
		}))
	_ = mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := plainRunner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "p-1"}); err != nil {
			return err
		}
		// TimeoutJobDefinition with nil mgr runs inside caller's UOW.
		jd := plainRunner.TimeoutJobDefinition(nil)
		_ = jd.Validate(json.RawMessage(`{bad`))
		return jd.Handle(uctx, jobs.Job{ID: "j1", Payload: json.RawMessage(`{"process_type":"plain","correlation_id":"p-1","job_id":"j1"}`)})
	})
}
