package statemachine_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/statemachine"
	smdb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type orderEntity struct {
	ID       string
	TenantID string
	State    string
	Paid     bool
}

func buildOrderDef(opts ...statemachine.TransitionOption[*orderEntity, string, string]) *statemachine.Definition[*orderEntity, string, string] {
	b := statemachine.NewBuilder[*orderEntity, string, string](
		"order",
		func(o *orderEntity) string { return o.State },
		func(o *orderEntity, s string) { o.State = s },
	).
		Initial("draft").
		WithEntityID(func(o *orderEntity) string { return o.ID }).
		WithTenantID(func(o *orderEntity) string { return o.TenantID })

	b.State("draft").Permit("submit", "pending", opts...)
	b.State("pending").Permit("pay", "paid")
	b.State("paid")
	def, err := b.Build()
	if err != nil {
		panic(err)
	}
	return def
}

func TestUC_SM_01_ValidTransitionWritesHistoryInSameTransaction(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.StateMachineMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		histStore := smdb.NewHistoryStore(env.Dialect)
		rec := smdb.NewHistoryRecorder[*orderEntity, string, string](histStore)
		runner, err := statemachine.NewRunner(
			buildOrderDef(),
			statemachine.WithOnTransition(rec.OnTransition),
			statemachine.WithEntityType[*orderEntity, string, string]("order"),
			statemachine.WithClock[*orderEntity, string, string](ucharness.NewDefaultClock().Now),
		)
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		histTbl := env.Observer.Table("pangolin_statemachine", "history")

		t.Run("happy-transition-updates-state-and-writes-history-atomically", func(t *testing.T) {
			ord := &orderEntity{ID: "Inv-1", TenantID: "t-alpha", State: "draft"}
			var tr statemachine.Transition[*orderEntity, string, string]
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				tr, err = runner.Fire(work, ord, "submit", statemachine.WithReason("customer-checkout"))
				return err
			}); err != nil {
				t.Fatalf("Fire: %v", err)
			}
			if ord.State != "pending" || tr.From != "draft" || tr.To != "pending" || !tr.Changed {
				t.Fatalf("unexpected transition: ord=%+v tr=%+v", ord, tr)
			}
			if env.Observer.Count(t, histTbl, "entity_id='Inv-1' AND from_state='draft' AND to_state='pending'") != 1 {
				t.Fatal("expected 1 history row in DB")
			}
		})

		t.Run("negative-rollback-leaves-zero-history", func(t *testing.T) {
			ord := &orderEntity{ID: "Inv-rb", TenantID: "t-alpha", State: "draft"}
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := runner.Fire(work, ord, "submit"); err != nil {
					return err
				}
				return errors.New("abort-after-fire")
			})
			if env.Observer.Count(t, histTbl, "entity_id='Inv-rb'") != 0 {
				t.Fatal("rolled-back Fire left history row")
			}
		})

		t.Run("boundary-cross-tenant-entity-rejected-with-ErrTenantMismatch", func(t *testing.T) {
			foreign := &orderEntity{ID: "Inv-beta", TenantID: "t-beta", State: "draft"}
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := runner.Fire(work, foreign, "submit")
				return err
			})
			if !errors.Is(err, statemachine.ErrTenantMismatch) {
				t.Fatalf("cross-tenant Fire err = %v, want ErrTenantMismatch", err)
			}
		})
	})
}

func TestUC_SM_02_DisallowedTriggerReturnsTransitionError(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sm_02")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	runner, _ := statemachine.NewRunner(buildOrderDef())

	t.Run("negative-trigger-not-permitted-from-draft-returns-TransitionError", func(t *testing.T) {
		ord := &orderEntity{ID: "o1", TenantID: "t-alpha", State: "draft"}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "pay")
			return err
		})
		var te *statemachine.TransitionError[string, string]
		if !errors.As(err, &te) || !errors.Is(err, statemachine.ErrTransitionNotPermitted) {
			t.Fatalf("err = %v, want *TransitionError / ErrTransitionNotPermitted", err)
		}
		if te.FromState != "draft" || te.Trigger != "pay" || ord.State != "draft" {
			t.Fatalf("unexpected TransitionError=%+v or state=%q", te, ord.State)
		}
	})

	t.Run("happy-permitted-triggers-reflects-current-state", func(t *testing.T) {
		ord := &orderEntity{ID: "o2", TenantID: "t-alpha", State: "draft"}
		info, err := runner.PermittedTriggers(ctx, ord)
		if err != nil || len(info) != 1 || info[0].Trigger != "submit" {
			t.Fatalf("PermittedTriggers = (%+v, %v)", info, err)
		}
	})

	t.Run("boundary-fire-outside-writable-uow-returns-ErrBoundary", func(t *testing.T) {
		ord := &orderEntity{ID: "o3", TenantID: "t-alpha", State: "draft"}
		if _, err := runner.Fire(ctx, ord, "submit"); !errors.Is(err, statemachine.ErrBoundary) {
			t.Fatalf("Fire outside UOW err = %v, want ErrBoundary", err)
		}
	})
}

func TestUC_SM_03_GuardFailureReturnsCodeAndReasonStateUnchanged(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sm_03")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	def := buildOrderDef(statemachine.WithGuard[*orderEntity, string, string]("must-be-paid", func(_ context.Context, o *orderEntity) (statemachine.GuardResult, error) {
		if !o.Paid {
			return statemachine.GuardFail("UNPAID", "payment is required before submit"), nil
		}
		return statemachine.GuardOK(), nil
	}))
	runner, _ := statemachine.NewRunner(def)

	t.Run("negative-guard-failure-preserves-state-and-reports-code-and-reason", func(t *testing.T) {
		ord := &orderEntity{ID: "o-unpaid", TenantID: "t-alpha", State: "draft", Paid: false}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		var te *statemachine.TransitionError[string, string]
		if !errors.As(err, &te) || len(te.UnmetGuards) != 1 {
			t.Fatalf("err = %v, want TransitionError with 1 UnmetGuard", err)
		}
		gf := te.UnmetGuards[0]
		if gf.Code != "UNPAID" || gf.Reason != "payment is required before submit" || ord.State != "draft" {
			t.Fatalf("GuardFailure = %+v, state=%q", gf, ord.State)
		}
	})

	t.Run("happy-guard-passes-when-paid", func(t *testing.T) {
		ord := &orderEntity{ID: "o-paid", TenantID: "t-alpha", State: "draft", Paid: true}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		if err != nil || ord.State != "pending" {
			t.Fatalf("err=%v state=%q", err, ord.State)
		}
	})

	t.Run("boundary-canfire-inspects-guard-without-mutating-state", func(t *testing.T) {
		ord := &orderEntity{ID: "o-can", TenantID: "t-alpha", State: "draft", Paid: false}
		ok, fails, err := runner.CanFire(ctx, ord, "submit")
		if err != nil || ok || len(fails) != 1 || fails[0].Code != "UNPAID" || ord.State != "draft" {
			t.Fatalf("CanFire = (%v, %+v, %v)", ok, fails, err)
		}
	})
}

type smAuthz struct{ allow atomic.Bool }

func (a *smAuthz) Authorize(context.Context, string) error {
	if a.allow.Load() {
		return nil
	}
	return scope.ErrDenied
}

func TestUC_SM_04_RequirePermissionEnforced(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sm_04")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	authz := &smAuthz{}
	def := buildOrderDef(statemachine.RequirePermission[*orderEntity, string, string]("orders.submit"))
	runner, _ := statemachine.NewRunner(def, statemachine.WithAuthorizer[*orderEntity, string, string](authz))

	t.Run("negative-missing-permission-denied-and-state-unchanged", func(t *testing.T) {
		authz.allow.Store(false)
		ord := &orderEntity{ID: "o-perm", TenantID: "t-alpha", State: "draft"}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		if err == nil || ord.State != "draft" {
			t.Fatalf("expected denial and unchanged state, got err=%v state=%q", err, ord.State)
		}
	})

	t.Run("happy-granted-permission-transitions", func(t *testing.T) {
		authz.allow.Store(true)
		ord := &orderEntity{ID: "o-perm-ok", TenantID: "t-alpha", State: "draft"}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		if err != nil || ord.State != "pending" {
			t.Fatalf("err=%v state=%q", err, ord.State)
		}
	})

	t.Run("boundary-require-permission-without-authorizer-fails-closed", func(t *testing.T) {
		if _, err := statemachine.NewRunner(def); err == nil {
			// Or Fire fails closed when authorizer nil.
			noAuthRunner, _ := statemachine.NewRunner(def)
			ord := &orderEntity{ID: "o-noauth", TenantID: "t-alpha", State: "draft"}
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := noAuthRunner.Fire(work, ord, "submit")
				return err
			})
			if err == nil {
				t.Fatal("expected Fire with RequirePermission and nil Authorizer to fail closed")
			}
		}
	})
}

func TestUC_SM_05_ActionErrorRollsBackHistoryAndLocalEvents(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sm_05")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.StateMachineMigration(env.Engine),
	)

	var eventHandled atomic.Int64
	bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, local.Handler{
		Event: statemachine.StateChangedEvent[*orderEntity, string, string]{},
		Handle: func(context.Context, any) error {
			eventHandled.Add(1)
			return nil
		},
	})
	res := &eventsdb.Resource{Base: env.Resource, Local: bus}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5e9, CleanupTimeout: 2e9, HookTimeout: 1e9, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	histStore := smdb.NewHistoryStore(env.Dialect)
	rec := smdb.NewHistoryRecorder[*orderEntity, string, string](histStore)
	histTbl := env.Observer.Table("pangolin_statemachine", "history")

	var actionErr atomic.Bool
	errAction := errors.New("action-boom")
	def := buildOrderDef(statemachine.WithAction[*orderEntity, string, string](func(context.Context, statemachine.Transition[*orderEntity, string, string]) error {
		if actionErr.Load() {
			return errAction
		}
		return nil
	}))
	runner, _ := statemachine.NewRunner(
		def,
		statemachine.WithOnTransition(rec.OnTransition),
		statemachine.WithLocalBus[*orderEntity, string, string](bus),
		statemachine.WithEntityType[*orderEntity, string, string]("order"),
	)

	t.Run("negative-action-failure-rolls-back-history-and-no-local-event", func(t *testing.T) {
		actionErr.Store(true)
		eventHandled.Store(0)
		ord := &orderEntity{ID: "o-act-fail", TenantID: "t-alpha", State: "draft"}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		if !errors.Is(err, errAction) {
			t.Fatalf("err = %v, want errAction", err)
		}
		if eventHandled.Load() != 0 || env.Observer.Count(t, histTbl, "entity_id='o-act-fail'") != 0 {
			t.Fatalf("action failure leaked event=%d or history", eventHandled.Load())
		}
	})

	t.Run("happy-action-success-commits-history-and-local-event", func(t *testing.T) {
		actionErr.Store(false)
		eventHandled.Store(0)
		ord := &orderEntity{ID: "o-act-ok", TenantID: "t-alpha", State: "draft"}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		if err != nil || eventHandled.Load() != 1 || env.Observer.Count(t, histTbl, "entity_id='o-act-ok'") != 1 {
			t.Fatalf("happy Fire err=%v events=%d", err, eventHandled.Load())
		}
	})

	t.Run("boundary-onentry-error-also-rolls-back", func(t *testing.T) {
		errEntry := errors.New("entry-boom")
		b := statemachine.NewBuilder[*orderEntity, string, string](
			"entry-fail",
			func(o *orderEntity) string { return o.State },
			func(o *orderEntity, s string) { o.State = s },
		).Initial("draft").WithEntityID(func(o *orderEntity) string { return o.ID }).WithTenantID(func(o *orderEntity) string { return o.TenantID })
		b.State("draft").Permit("submit", "pending")
		b.State("pending").OnEntry(func(context.Context, statemachine.Transition[*orderEntity, string, string]) error { return errEntry })
		d2, _ := b.Build()
		r2, _ := statemachine.NewRunner(d2, statemachine.WithOnTransition(rec.OnTransition), statemachine.WithLocalBus[*orderEntity, string, string](bus))

		ord := &orderEntity{ID: "o-entry-fail", TenantID: "t-alpha", State: "draft"}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := r2.Fire(work, ord, "submit")
			return err
		})
		if !errors.Is(err, errEntry) || env.Observer.Count(t, histTbl, "entity_id='o-entry-fail'") != 0 {
			t.Fatalf("OnEntry err=%v", err)
		}
	})
}

func TestUC_SM_06_EmitsStateChangedEventLocalEventInSameUOW(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "sm_06")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine))

	var gotEvents []statemachine.StateChangedEvent[*orderEntity, string, string]
	bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, local.Handler{
		Event: statemachine.StateChangedEvent[*orderEntity, string, string]{},
		Handle: func(_ context.Context, ev any) error {
			e := ev.(statemachine.StateChangedEvent[*orderEntity, string, string])
			gotEvents = append(gotEvents, e)
			return nil
		},
	})
	res := &eventsdb.Resource{Base: env.Resource, Local: bus}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5e9, CleanupTimeout: 2e9, HookTimeout: 1e9, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	def := buildOrderDef()
	runner, _ := statemachine.NewRunner(
		def,
		statemachine.WithLocalBus[*orderEntity, string, string](bus),
		statemachine.WithEntityType[*orderEntity, string, string]("order"),
	)

	t.Run("happy-transition-emits-StateChangedEvent-with-from-to-trigger-and-reason", func(t *testing.T) {
		gotEvents = nil
		ord := &orderEntity{ID: "o-ev-1", TenantID: "t-alpha", State: "draft"}
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit", statemachine.WithReason("customer-checkout"))
			return err
		}); err != nil {
			t.Fatalf("Fire: %v", err)
		}
		if len(gotEvents) != 1 {
			t.Fatalf("expected 1 StateChangedEvent, got %d", len(gotEvents))
		}
		ev := gotEvents[0]
		if ev.Transition.From != "draft" || ev.Transition.To != "pending" || ev.Transition.Trigger != "submit" || ev.Transition.Reason != "customer-checkout" {
			t.Fatalf("unexpected StateChangedEvent: %+v", ev)
		}
	})

	t.Run("negative-failed-guard-emits-zero-local-events", func(t *testing.T) {
		gotEvents = nil
		ord := &orderEntity{ID: "o-ev-2", TenantID: "t-alpha", State: "paid"} // no submit trigger from paid
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := runner.Fire(work, ord, "submit")
			return err
		})
		if len(gotEvents) != 0 {
			t.Fatalf("expected 0 events on invalid transition, got %d", len(gotEvents))
		}
	})

	t.Run("boundary-uow-rollback-suppresses-local-event-delivery", func(t *testing.T) {
		gotEvents = nil
		ord := &orderEntity{ID: "o-ev-3", TenantID: "t-alpha", State: "draft"}
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if _, err := runner.Fire(work, ord, "submit"); err != nil {
				return err
			}
			return errors.New("abort-after-fire")
		})
		if len(gotEvents) != 0 {
			t.Fatalf("rolled-back UOW still delivered %d StateChangedEvents", len(gotEvents))
		}
	})
}

func TestUC_SM_07_InvalidGraphReturnsErrInvalidGraphAtBuild(t *testing.T) {
	t.Run("negative-unreachable-state-or-missing-initial-returns-ErrInvalidGraph", func(t *testing.T) {
		// Initial state missing / never defined.
		bNoInit := statemachine.NewBuilder[*orderEntity, string, string](
			"no-init",
			func(o *orderEntity) string { return o.State },
			func(o *orderEntity, s string) { o.State = s },
		)
		bNoInit.State("draft").Permit("go", "done")
		bNoInit.State("done")
		if _, err := bNoInit.Build(); !errors.Is(err, statemachine.ErrInvalidGraph) {
			t.Fatalf("missing Initial err = %v, want ErrInvalidGraph", err)
		}

		// Transition points to undeclared target state.
		bBadTarget := statemachine.NewBuilder[*orderEntity, string, string](
			"bad-target",
			func(o *orderEntity) string { return o.State },
			func(o *orderEntity, s string) { o.State = s },
		).Initial("draft")
		bBadTarget.State("draft").Permit("go", "ghost_state")
		if _, err := bBadTarget.Build(); !errors.Is(err, statemachine.ErrInvalidGraph) {
			t.Fatalf("undeclared target err = %v, want ErrInvalidGraph", err)
		}
	})

	t.Run("negative-unreachable-orphan-state-returns-ErrInvalidGraph", func(t *testing.T) {
		bOrphan := statemachine.NewBuilder[*orderEntity, string, string](
			"orphan",
			func(o *orderEntity) string { return o.State },
			func(o *orderEntity, s string) { o.State = s },
		).Initial("draft").RejectUnreachable()
		bOrphan.State("draft").Permit("go", "done")
		bOrphan.State("done")
		bOrphan.State("island") // unreachable from Initial!
		if _, err := bOrphan.Build(); !errors.Is(err, statemachine.ErrInvalidGraph) {
			t.Fatalf("unreachable state err = %v, want ErrInvalidGraph", err)
		}
	})

	t.Run("happy-valid-graph-builds-and-exports-mermaid", func(t *testing.T) {
		def := buildOrderDef()
		if len(def.UnreachableStates()) != 0 || len(def.States()) != 3 || def.Mermaid() == "" {
			t.Fatalf("unexpected valid graph: states=%v unreachable=%v", def.States(), def.UnreachableStates())
		}
	})
}

func TestUC_SM_08_HistoryPaginatedQueryAndTenantIsolation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.StateMachineMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		histStore := smdb.NewHistoryStore(env.Dialect)
		rec := smdb.NewHistoryRecorder[*orderEntity, string, string](histStore)

		b := statemachine.NewBuilder[*orderEntity, string, string](
			"ticket",
			func(o *orderEntity) string { return o.State },
			func(o *orderEntity, s string) { o.State = s },
		).Initial("open").WithEntityID(func(o *orderEntity) string { return o.ID }).WithTenantID(func(o *orderEntity) string { return o.TenantID })
		b.State("open").Permit("triage", "triaged")
		b.State("triaged").Permit("resolve", "resolved")
		b.State("resolved").Permit("close", "closed")
		b.State("closed")
		def, _ := b.Build()
		runner, _ := statemachine.NewRunner(def, statemachine.WithOnTransition(rec.OnTransition), statemachine.WithEntityType[*orderEntity, string, string]("ticket"))

		// Record 3 transitions in t-alpha and 1 in t-beta.
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			tkt := &orderEntity{ID: "tkt-a1", TenantID: "t-alpha", State: "open"}
			for _, trig := range []string{"triage", "resolve", "close"} {
				if _, err := runner.Fire(work, tkt, trig); err != nil {
					return err
				}
			}
			return nil
		})
		_ = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			tkt := &orderEntity{ID: "tkt-b1", TenantID: "t-beta", State: "open"}
			_, err := runner.Fire(work, tkt, "triage")
			return err
		})

		t.Run("happy-paginated-list-returns-ordered-pages-within-alpha-tenant", func(t *testing.T) {
			var p1, p2 smdb.HistoryPage
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var e error
				p1, e = histStore.List(work, smdb.HistoryFilter{MachineName: "ticket", EntityID: "tkt-a1", Limit: 2, Offset: 0})
				if e != nil {
					return e
				}
				p2, e = histStore.List(work, smdb.HistoryFilter{MachineName: "ticket", EntityID: "tkt-a1", Limit: 2, Offset: 2})
				return e
			})
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if p1.Total != 3 || len(p1.Items) != 2 || len(p2.Items) != 1 {
				t.Fatalf("pages = (p1=%+v, p2=%+v), want total=3, len=2 and 1", p1, p2)
			}
		})

		t.Run("negative-beta-tenant-sees-only-beta-history-never-alpha", func(t *testing.T) {
			var pb smdb.HistoryPage
			_ = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				var e error
				pb, e = histStore.List(work, smdb.HistoryFilter{Limit: 10})
				return e
			})
			if pb.Total != 1 || pb.Items[0].EntityID != "tkt-b1" {
				t.Fatalf("beta history leaked or missing: %+v", pb)
			}
		})

		t.Run("boundary-query-outside-uow-rejected", func(t *testing.T) {
			if _, err := histStore.List(alphaCtx, smdb.HistoryFilter{Limit: 10}); !errors.Is(err, uow.ErrRequired) {
				t.Fatalf("List outside UOW err = %v, want ErrRequired", err)
			}
			_ = scope.ScopeRef{}
		})
	})
}
