package processmanager_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type outboxAdapter struct {
	pub *outbox.Publisher
}

func (a outboxAdapter) Publish(ctx context.Context, ev any) error {
	env, err := distributed.NewEnvelope(ctx, "processmanager", "pm.cmd", 1, ev)
	if err != nil {
		return err
	}
	return a.pub.Publish(ctx, env)
}

type memTimeoutScheduler struct {
	scheduled []jobs.Job
	cancelled []string
}

func (m *memTimeoutScheduler) ScheduleTimeout(_ context.Context, j jobs.Job) error {
	m.scheduled = append(m.scheduled, j)
	return nil
}

func (m *memTimeoutScheduler) CancelTimeout(_ context.Context, jobID string) error {
	m.cancelled = append(m.cancelled, jobID)
	return nil
}

func setupPM(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*processmanager.Runner, uow.UnitOfWorkManager, *ucharness.Actors, *memTimeoutScheduler) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.ProcessManagerMigration(env.Engine),
	)
	pmStore, err := pmdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("pmdb.NewStore: %v", err)
	}
	dReg, _ := distributed.NewRegistry(distributed.Schema{Type: "pm.cmd", Version: 1})
	evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
		Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second, MaxAttempts: 3,
	})
	pub, _ := outbox.NewPublisher(dReg, evStore)
	sched := &memTimeoutScheduler{}

	runner, err := processmanager.NewRunner(pmStore,
		processmanager.WithClock(clk),
		processmanager.WithOutbox(outboxAdapter{pub: pub}),
		processmanager.WithTimeoutScheduler(sched),
	)
	if err != nil {
		t.Fatalf("processmanager.NewRunner: %v", err)
	}

	res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return runner, mgr, actors, sched
}

func makePMInboxEnv(ctx context.Context, eventID, evType, corrID string) distributed.Envelope {
	b, _ := scope.Current(ctx)
	payload, _ := json.Marshal(map[string]string{"corr_id": corrID})
	return distributed.Envelope{
		ID:            eventID,
		Type:          evType,
		SchemaVersion: 1,
		TenantID:      b.Ref.TenantID,
		ScopeKind:     b.Ref.Kind,
		ScopeID:       b.Ref.ID,
		Payload:       payload,
		OccurredAt:    time.Now().UTC(),
		Producer:      "orders",
	}
}

func corrFromPayload(env distributed.Envelope) (string, error) {
	var p struct {
		CorrID string `json:"corr_id"`
	}
	if err := json.Unmarshal(env.Payload, &p); err != nil || p.CorrID == "" {
		return "", errors.New("missing corr_id")
	}
	return p.CorrID, nil
}

func TestUC_PM_01_HandleInboxEventCreatesInstanceAndWritesOutboxAtomically(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		runner, mgr, actors, _ := setupPM(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		def := processmanager.NewDefinition("order.saga", "pending").
			CorrelateBy("order.created", corrFromPayload).
			OnStartEvent("order.created", func(ctx context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.RecordStep("reserve")
				sc.SetState("reserved")
				return sc.Publish(map[string]string{"cmd": "reserve_stock", "id": sc.CorrelationID()})
			})
		if err := runner.Register(def); err != nil {
			t.Fatalf("Register: %v", err)
		}

		obxTbl := env.Observer.Table("pangolin_events", "outbox")
		pmTbl := env.Observer.Table("pangolin_processmanager", "instances")

		t.Run("happy-inbox-event-advances-saga-and-persists-outbox-in-same-tx", func(t *testing.T) {
			ev := makePMInboxEnv(alphaCtx, "ev-pm-1", "order.created", "ord-100")
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, ev)
			}); err != nil {
				t.Fatalf("HandleInboxEvent: %v", err)
			}
			inst, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "order.saga", "ord-100")
			})
			if err != nil || inst.State != "reserved" {
				t.Fatalf("Get = (%+v, %v)", inst, err)
			}
			if env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'") != 1 || env.Observer.Count(t, pmTbl, "correlation_id='ord-100'") != 1 {
				t.Fatal("expected both saga instance and outbox command persisted")
			}
		})

		t.Run("negative-rollback-leaves-zero-instance-and-zero-outbox", func(t *testing.T) {
			ev := makePMInboxEnv(alphaCtx, "ev-pm-rb", "order.created", "ord-rb")
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if err := runner.HandleInboxEvent(work, ev); err != nil {
					return err
				}
				return errors.New("abort-tx")
			})
			if err == nil {
				t.Fatal("expected rollback")
			}
			if env.Observer.Count(t, pmTbl, "correlation_id='ord-rb'") != 0 || env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'") != 1 {
				t.Fatal("rollback leaked saga or outbox row")
			}
		})

		t.Run("boundary-outside-uow-returns-ErrBoundary", func(t *testing.T) {
			ev := makePMInboxEnv(alphaCtx, "ev-pm-nouow", "order.created", "ord-nouow")
			if err := runner.HandleInboxEvent(alphaCtx, ev); !errors.Is(err, processmanager.ErrBoundary) {
				t.Fatalf("outside UOW err = %v, want ErrBoundary", err)
			}
		})
	})
}

func TestUC_PM_02_DuplicateEventIsIdempotent(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "pm_02")
	clk := ucharness.NewDefaultClock()
	runner, mgr, actors, _ := setupPM(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	var execs int
	def := processmanager.NewDefinition("dup.saga", "init").
		CorrelateBy("dup.ev", corrFromPayload).
		OnStartEvent("dup.ev", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			execs++
			sc.SetState("done")
			sc.Complete()
			return nil
		})
	_ = runner.Register(def)
	ev := makePMInboxEnv(alphaCtx, "ev-dup-1", "dup.ev", "c-dup-1")

	t.Run("happy-second-delivery-of-same-event-is-idempotent", func(t *testing.T) {
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, ev)
		})
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, ev)
		}); err != nil {
			t.Fatalf("duplicate HandleInboxEvent: %v", err)
		}
		if execs != 1 {
			t.Fatalf("expected handler called once, got %d", execs)
		}
	})

	t.Run("negative-unknown-event-type-ignored-or-no-instance", func(t *testing.T) {
		unknown := makePMInboxEnv(alphaCtx, "ev-unk", "unknown.ev", "c-unk")
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, unknown)
		})
		if err != nil {
			// Either ignored cleanly or error without creating instance; ensure zero instance!
			t.Logf("unknown event returned err=%v", err)
		}
		if _, gerr := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) { return runner.Get(c, "dup.saga", "c-unk") }); !errors.Is(gerr, processmanager.ErrNotFound) {
			t.Fatalf("expected no instance created for unknown event, got %v", gerr)
		}
	})

	t.Run("boundary-get-nonexistent-correlation-returns-ErrNotFound", func(t *testing.T) {
		if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) { return runner.Get(c, "dup.saga", "missing") }); !errors.Is(err, processmanager.ErrNotFound) {
			t.Fatalf("Get missing err = %v, want ErrNotFound", err)
		}
	})
}

func TestUC_PM_03_ScheduledTimeoutWithTokenTriggersCompensationAndStaleTokenNoOp(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		runner, mgr, actors, _ := setupPM(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		var compLog []string
		var activeTok string
		def := processmanager.NewDefinition("pay.saga", "init").
			CorrelateBy("pay.start", corrFromPayload).
			OnStartEvent("pay.start", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.RecordStep("hold_funds")
				sc.SetState("awaiting_confirm")
				tok, err := sc.ScheduleTimeout(time.Minute)
				activeTok = tok
				return err
			}).
			Compensate("hold_funds", func(_ context.Context, _ *processmanager.SagaContext) error {
				compLog = append(compLog, "refund_funds")
				return nil
			}).
			OnTimeout(func(_ context.Context, sc *processmanager.SagaContext) error {
				sc.TriggerCompensation("timed_out")
				return nil
			})
		_ = runner.Register(def)

		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, makePMInboxEnv(alphaCtx, "ev-t-1", "pay.start", "pay-1"))
		})

		t.Run("negative-stale-timeout-token-is-noop-returns-false", func(t *testing.T) {
			var ran bool
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				ran, err = runner.HandleTimeout(work, "pay.saga", "pay-1", "stale-wrong-token")
				return err
			}); err != nil || ran || len(compLog) != 0 {
				t.Fatalf("stale timeout = (%v, %v) compLog=%v, want false/nil/empty", ran, err, compLog)
			}
		})

		t.Run("happy-active-timeout-token-triggers-compensation-and-sets-state", func(t *testing.T) {
			var ran bool
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				ran, err = runner.HandleTimeout(work, "pay.saga", "pay-1", activeTok)
				return err
			}); err != nil || !ran || len(compLog) != 1 || compLog[0] != "refund_funds" {
				t.Fatalf("active timeout = (%v, %v) compLog=%v", ran, err, compLog)
			}
		})

		t.Run("boundary-replaying-consumed-timeout-token-is-noop", func(t *testing.T) {
			var ran bool
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				ran, err = runner.HandleTimeout(work, "pay.saga", "pay-1", activeTok)
				return err
			}); err != nil || ran {
				t.Fatalf("replayed timeout = (%v, %v), want (false, nil)", ran, err)
			}
		})
	})
}

func TestUC_PM_04_StepFailureExecutesCompensationsInReverseOrder(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "pm_04")
	clk := ucharness.NewDefaultClock()
	runner, mgr, actors, _ := setupPM(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	var order []string
	def := processmanager.NewDefinition("ship.saga", "start").
		CorrelateBy("ship.s1", corrFromPayload).
		CorrelateBy("ship.s2", corrFromPayload).
		CorrelateBy("ship.s3", corrFromPayload).
		OnStartEvent("ship.s1", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.RecordStep("step1")
			sc.SetState("s1")
			return nil
		}).
		OnEvent("ship.s2", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.RecordStep("step2")
			sc.SetState("s2")
			return nil
		}).
		OnEvent("ship.s3", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.TriggerCompensation("inventory_short")
			return nil
		}).
		Compensate("step1", func(_ context.Context, _ *processmanager.SagaContext) error {
			order = append(order, "comp1")
			return nil
		}).
		Compensate("step2", func(_ context.Context, _ *processmanager.SagaContext) error {
			order = append(order, "comp2")
			return nil
		})
	_ = runner.Register(def)

	t.Run("happy-reverse-compensation-order-comp2-then-comp1", func(t *testing.T) {
		for idx, evT := range []string{"ship.s1", "ship.s2", "ship.s3"} {
			ev := makePMInboxEnv(alphaCtx, "ev-rev-"+evT, evT, "ship-1")
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, ev)
			}); err != nil {
				t.Fatalf("step %d (%s): %v", idx, evT, err)
			}
		}
		if len(order) != 2 || order[0] != "comp2" || order[1] != "comp1" {
			t.Fatalf("compensation order = %v, want [comp2 comp1]", order)
		}
	})

	t.Run("negative-compensation-failure-keeps-instance-from-completing-silently", func(t *testing.T) {
		defFail := processmanager.NewDefinition("failcomp.saga", "start").
			CorrelateBy("fc.go", corrFromPayload).
			OnStartEvent("fc.go", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.RecordStep("a")
				sc.TriggerCompensation("boom")
				return nil
			}).
			Compensate("a", func(context.Context, *processmanager.SagaContext) error {
				return errors.New("comp-err")
			})
		_ = runner.Register(defFail)
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, makePMInboxEnv(alphaCtx, "ev-fc-1", "fc.go", "fc-1"))
		})
		if err == nil {
			t.Fatal("expected compensation handler error to surface")
		}
	})

	t.Run("boundary-invalid-definition-without-correlator-rejected", func(t *testing.T) {
		bad := processmanager.NewDefinition("", "init")
		if err := runner.Register(bad); !errors.Is(err, processmanager.ErrInvalid) {
			t.Fatalf("Register empty processType err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_PM_06_SameCorrelationIDAcrossTenantsIsolated(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		runner, mgr, actors, _ := setupPM(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		def := processmanager.NewDefinition("iso.saga", "init").
			CorrelateBy("iso.ev", corrFromPayload).
			OnStartEvent("iso.ev", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.SetState("state-" + sc.TenantID())
				return nil
			})
		_ = runner.Register(def)

		t.Run("happy-alpha-and-beta-share-correlation-id-independently", func(t *testing.T) {
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, makePMInboxEnv(alphaCtx, "ev-iso-a", "iso.ev", "shared-corr"))
			})
			_ = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, makePMInboxEnv(betaCtx, "ev-iso-b", "iso.ev", "shared-corr"))
			})
			ia, _ := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "iso.saga", "shared-corr")
			})
			ib, _ := ucharness.InQuery(mgr, betaCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "iso.saga", "shared-corr")
			})
			if ia.State != "state-t-alpha" || ib.State != "state-t-beta" {
				t.Fatalf("tenant cross-talk: ia=%+v ib=%+v", ia, ib)
			}
		})

		t.Run("negative-envelope-tenant-mismatch-with-scope-rejected", func(t *testing.T) {
			spoof := makePMInboxEnv(alphaCtx, "ev-spoof", "iso.ev", "corr-spoof")
			spoof.TenantID = "t-beta"
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, spoof)
			})
			if !errors.Is(err, processmanager.ErrTenantMismatch) {
				t.Fatalf("mismatched tenant err = %v, want ErrTenantMismatch", err)
			}
		})

		t.Run("boundary-case-variant-tenant-T-ALPHA-isolated", func(t *testing.T) {
			actors.EnsureScope(t, scope.ScopeRef{TenantID: "T-ALPHA", Kind: "tenant", ID: "T-ALPHA"})
			upperCtx := actors.AsUser(t, "T-ALPHA", "carol")
			if _, err := ucharness.InQuery(mgr, upperCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "iso.saga", "shared-corr")
			}); !errors.Is(err, processmanager.ErrNotFound) {
				t.Fatalf("T-ALPHA saw t-alpha saga: %v", err)
			}
		})
	})
}
