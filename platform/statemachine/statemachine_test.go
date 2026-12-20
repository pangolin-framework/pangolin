package statemachine_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/statemachine"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type docState string
type docTrigger string

const (
	stateDraft    docState = "draft"
	stateReview   docState = "review"
	stateApproved docState = "approved"
	stateRejected docState = "rejected"
	stateArchived docState = "archived"
	stateOrphan   docState = "orphan"

	trigSubmit  docTrigger = "submit"
	trigApprove docTrigger = "approve"
	trigReject  docTrigger = "reject"
	trigRoute   docTrigger = "route"
	trigTouch   docTrigger = "touch"
	trigNoop    docTrigger = "noop"
	trigArchive docTrigger = "archive"
)

type orderDoc struct {
	ID     string
	Tenant string
	State  docState
	Amount int
	Notes  []string
	Urgent bool
}

func (o *orderDoc) GetID() string       { return o.ID }
func (o *orderDoc) GetTenantID() string { return o.Tenant }

type fakeAuth struct {
	allowed map[string]bool
}

func (a fakeAuth) Authorize(_ context.Context, perm string) error {
	if a.allowed[perm] {
		return nil
	}
	return scope.ErrDenied
}

type fakeTx struct {
	queue                 *local.Queue
	committed, rolledBack bool
}

func (t *fakeTx) BeforeCommit(ctx context.Context) error {
	if t.queue != nil {
		return t.queue.Drain(ctx, nil)
	}
	return nil
}
func (t *fakeTx) Commit(context.Context) error   { t.committed = true; return nil }
func (t *fakeTx) Rollback(context.Context) error { t.rolledBack = true; return nil }

type fakeResource struct {
	bus *local.Bus
	tx  *fakeTx
}

func (r *fakeResource) DatabaseKey() string       { return "test-db" }
func (r *fakeResource) RequiresTransaction() bool { return false }
func (r *fakeResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	tx := &fakeTx{}
	r.tx = tx
	if r.bus != nil {
		ctx, tx.queue = r.bus.Attach(ctx)
	}
	return ctx, tx, nil
}

func scopedCtx(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func newUOWManager(t *testing.T, bus *local.Bus) (uow.UnitOfWorkManager, *fakeResource) {
	t.Helper()
	res := &fakeResource{bus: bus}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	return mgr, res
}

func TestBuilderValidationAndMermaid(t *testing.T) {
	// Missing name, callbacks, states, initial.
	if _, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("", nil, nil).Build(); !errors.Is(err, statemachine.ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph, got %v", err)
	}

	// Duplicate initial, duplicate state, undeclared target, nil hooks/guards/resolvers/actions, empty perm, duplicate unguarded, ignore mixed.
	b := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("bad", func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s })
	b.Initial(stateDraft).Initial(stateReview)
	b.State(stateDraft).
		Permit(trigSubmit, stateOrphan,
			statemachine.WithGuard[*orderDoc, docState, docTrigger]("nilg", nil),
			statemachine.WithSyncGuard[*orderDoc, docState, docTrigger]("nilsg", nil),
			statemachine.RequirePermission[*orderDoc, docState, docTrigger](""),
		).
		Permit(trigApprove, stateDraft).
		Permit(trigApprove, stateDraft).
		PermitDynamic(trigRoute, nil).
		InternalTransition(trigTouch, nil).
		Ignore(trigNoop).
		Ignore(trigNoop).
		Permit(trigNoop, stateDraft).
		OnEntry(nil).
		OnExit(nil)
	b.State(stateDraft) // duplicate state
	if _, err := b.Build(); !errors.Is(err, statemachine.ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph, got %v", err)
	}

	// Undeclared initial state.
	b2 := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("no-init", func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s })
	b2.Initial(stateOrphan).State(stateDraft)
	if _, err := b2.Build(); !errors.Is(err, statemachine.ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph, got %v", err)
	}

	// Unreachable state check.
	b3 := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("unreach", func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s }).
		Initial(stateDraft).
		RejectUnreachable()
	b3.State(stateDraft).Permit(trigSubmit, stateReview)
	b3.State(stateReview)
	b3.State(stateOrphan)
	if _, err := b3.Build(); !errors.Is(err, statemachine.ErrInvalidGraph) || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("expected unreachable ErrInvalidGraph, got %v", err)
	}

	// Valid graph with Mermaid and introspection.
	def, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("order", func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s }).
		Initial(stateDraft).
		State(stateDraft).
		Permit(trigSubmit, stateReview, statemachine.WithDescription[*orderDoc, docState, docTrigger]("send to review")).
		InternalTransition(trigTouch, func(context.Context, *orderDoc) error { return nil }).
		Ignore(trigNoop).
		State(stateReview).
		PermitDynamic(trigRoute, func(_ context.Context, o *orderDoc) (docState, error) {
			if o.Urgent {
				return stateApproved, nil
			}
			return stateRejected, nil
		}).
		State(stateApproved).
		State(stateRejected).
		State(stateOrphan).
		Build()
	if err != nil {
		t.Fatalf("unexpected build err: %v", err)
	}
	if def.Name() != "order" || def.InitialState() != stateDraft || len(def.States()) != 5 {
		t.Fatalf("unexpected metadata: %s %s %v", def.Name(), def.InitialState(), def.States())
	}
	unreach := def.UnreachableStates()
	if len(unreach) != 3 { // approved, rejected, orphan (dynamic targets aren't static edges)
		t.Fatalf("unexpected unreachable: %v", unreach)
	}
	mmd := def.Mermaid()
	for _, want := range []string{"stateDiagram-v2", "[*] --> draft", "draft --> review : submit (send to review)", "[internal]", "[ignore]", "[dynamic]"} {
		if !strings.Contains(mmd, want) {
			t.Fatalf("mermaid missing %q:\n%s", want, mmd)
		}
	}
}

func TestRunnerFireGuardsEventsPermissionsAndRollback(t *testing.T) {
	if _, err := statemachine.NewRunner[*orderDoc, docState, docTrigger](nil); !errors.Is(err, statemachine.ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph on nil def, got %v", err)
	}

	var trace []string
	var events []statemachine.StateChangedEvent[*orderDoc, docState, docTrigger]
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, local.Handler{
		Event:    statemachine.StateChangedEvent[*orderDoc, docState, docTrigger]{},
		Priority: 10,
		Handle: func(_ context.Context, ev any) error {
			events = append(events, ev.(statemachine.StateChangedEvent[*orderDoc, docState, docTrigger]))
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	def, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("doc", func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s }).
		Initial(stateDraft).
		State(stateDraft).
		OnExit(func(_ context.Context, tr statemachine.Transition[*orderDoc, docState, docTrigger]) error {
			trace = append(trace, "exit:"+string(tr.From))
			return nil
		}).
		Permit(trigSubmit, stateReview,
			statemachine.WithSyncGuard[*orderDoc, docState, docTrigger]("positive_amount", func(o *orderDoc) statemachine.GuardResult {
				if o.Amount <= 0 {
					return statemachine.GuardFail("AMOUNT_ZERO", "amount must be positive")
				}
				return statemachine.GuardOK()
			}),
			statemachine.WithAction[*orderDoc, docState, docTrigger](func(_ context.Context, tr statemachine.Transition[*orderDoc, docState, docTrigger]) error {
				trace = append(trace, "action:"+string(tr.Trigger))
				return nil
			}),
		).
		InternalTransition(trigTouch, func(_ context.Context, o *orderDoc) error {
			o.Notes = append(o.Notes, "touched")
			return nil
		}, statemachine.WithGuard[*orderDoc, docState, docTrigger]("has_id", func(_ context.Context, o *orderDoc) (statemachine.GuardResult, error) {
			if o.ID == "" {
				return statemachine.GuardResult{OK: false}, nil
			}
			return statemachine.GuardOK(), nil
		})).
		Ignore(trigNoop).
		State(stateReview).
		OnEntry(func(_ context.Context, tr statemachine.Transition[*orderDoc, docState, docTrigger]) error {
			trace = append(trace, "entry:"+string(tr.To))
			return nil
		}).
		Permit(trigApprove, stateApproved,
			statemachine.RequirePermission[*orderDoc, docState, docTrigger]("docs.approve"),
			statemachine.WithGuard[*orderDoc, docState, docTrigger]("large_amount", func(_ context.Context, o *orderDoc) (statemachine.GuardResult, error) {
				if o.Amount > 1000 {
					return statemachine.GuardFail("NEEDS_VP", "requires VP"), nil
				}
				return statemachine.GuardOK(), nil
			}),
		).
		Permit(trigApprove, stateApproved,
			statemachine.RequirePermission[*orderDoc, docState, docTrigger]("docs.approve.vp"),
		).
		PermitDynamic(trigRoute, func(_ context.Context, o *orderDoc) (docState, error) {
			if o.Urgent {
				return stateApproved, nil
			}
			return stateOrphan, nil // undeclared!
		}).
		State(stateApproved).
		Permit(trigArchive, stateArchived).
		State(stateArchived).
		Build()
	if err != nil {
		t.Fatal(err)
	}

	fixedNow := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var onTransCalled int
	auth := fakeAuth{allowed: map[string]bool{"docs.approve": true}}
	runner, err := statemachine.NewRunner(def,
		statemachine.WithEntityType[*orderDoc, docState, docTrigger]("order_doc"),
		statemachine.WithAuthorizer[*orderDoc, docState, docTrigger](auth),
		statemachine.WithLocalBus[*orderDoc, docState, docTrigger](bus),
		statemachine.WithClock[*orderDoc, docState, docTrigger](clock.NewFake(fixedNow)),
		statemachine.WithOnTransition[*orderDoc, docState, docTrigger](func(_ context.Context, tr statemachine.Transition[*orderDoc, docState, docTrigger]) error {
			onTransCalled++
			trace = append(trace, "hook:"+string(tr.To))
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1", "u1")
	doc := &orderDoc{ID: "d1", Tenant: "t1", State: stateDraft, Amount: 0}

	// 1. Boundary checks: nil ctx, outside UOW, ReadOnly UOW, NonTransactional UOW.
	if _, err := runner.Fire(nil, doc, trigSubmit); !errors.Is(err, statemachine.ErrBoundary) {
		t.Fatalf("expected ErrBoundary for nil ctx, got %v", err)
	}
	if _, err := runner.Fire(ctx, doc, trigSubmit); !errors.Is(err, statemachine.ErrBoundary) {
		t.Fatalf("expected ErrBoundary outside UOW, got %v", err)
	}
	mgr, _ := newUOWManager(t, bus)
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		if _, err := runner.Fire(uctx, doc, trigSubmit); !errors.Is(err, statemachine.ErrBoundary) {
			t.Fatalf("expected ErrBoundary in ReadOnly UOW, got %v", err)
		}
		return nil
	})
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		// Tenant mismatch check.
		foreign := &orderDoc{ID: "d2", Tenant: "t2", State: stateDraft, Amount: 10}
		if _, err := runner.Fire(uctx, foreign, trigSubmit); !errors.Is(err, statemachine.ErrTenantMismatch) {
			t.Fatalf("expected ErrTenantMismatch, got %v", err)
		}
		if statemachine.ErrTenantMismatch.HTTPStatus() != http.StatusForbidden {
			t.Fatal("expected 403 on ErrTenantMismatch")
		}

		// Guard failure -> 409 TransitionError, state unchanged, no event.
		_, err := runner.Fire(uctx, doc, trigSubmit)
		var te *statemachine.TransitionError[docState, docTrigger]
		if !errors.As(err, &te) || !errors.Is(err, statemachine.ErrTransitionNotPermitted) {
			t.Fatalf("expected TransitionError, got %v", err)
		}
		if te.HTTPStatus() != http.StatusConflict || te.Code() != "STATEMACHINE_TRANSITION_NOT_PERMITTED" {
			t.Fatalf("unexpected error metadata: %d %s", te.HTTPStatus(), te.Code())
		}
		if len(te.UnmetGuards) != 1 || te.UnmetGuards[0].Code != "AMOUNT_ZERO" {
			t.Fatalf("unexpected unmet guards: %+v", te.UnmetGuards)
		}
		if doc.State != stateDraft || !strings.Contains(te.Error(), "AMOUNT_ZERO") {
			t.Fatalf("state mutated or bad message: %s %s", doc.State, te.Error())
		}

		// Ignored trigger -> no change, no hooks, no event.
		tr, err := runner.Fire(uctx, doc, trigNoop)
		if err != nil || !tr.Ignored || tr.Changed {
			t.Fatalf("expected ignored transition, got %+v %v", tr, err)
		}

		// Internal transition -> runs action, no state change, no event.
		tr, err = runner.Fire(uctx, doc, trigTouch)
		if err != nil || !tr.Internal || tr.Changed || len(doc.Notes) != 1 {
			t.Fatalf("expected internal transition, got %+v %v", tr, err)
		}

		// Now satisfy guard and submit!
		doc.Amount = 500
		tr, err = runner.Fire(uctx, doc, trigSubmit, statemachine.WithReason("ready"))
		if err != nil || !tr.Changed || tr.From != stateDraft || tr.To != stateReview || tr.Reason != "ready" || !tr.At.Equal(fixedNow) {
			t.Fatalf("unexpected submit result: %+v %v", tr, err)
		}
		return nil
	})
	if len(events) != 1 || events[0].Transition.To != stateReview || onTransCalled != 1 {
		t.Fatalf("expected 1 local event & hook, got %d / %d", len(events), onTransCalled)
	}
	wantTrace := "exit:draft,action:submit,entry:review,hook:review"
	if strings.Join(trace, ",") != wantTrace {
		t.Fatalf("unexpected hook order: %s vs %s", strings.Join(trace, ","), wantTrace)
	}

	// Read-only PermittedTriggers & CanFire (outside writable UOW).
	triggers, err := runner.PermittedTriggers(ctx, doc)
	if err != nil || len(triggers) != 2 { // approve, route
		t.Fatalf("PermittedTriggers: %+v %v", triggers, err)
	}
	okFire, unmet, err := runner.CanFire(ctx, doc, trigApprove)
	if err != nil || !okFire || len(unmet) != 0 {
		t.Fatalf("CanFire approve: %v %+v %v", okFire, unmet, err)
	}
	// Amount > 1000 fails first approve rule AND lacks VP perm for second rule.
	doc.Amount = 2000
	okFire, unmet, err = runner.CanFire(ctx, doc, trigApprove)
	if err != nil || okFire || len(unmet) != 2 {
		t.Fatalf("expected 2 unmet guards for large amount, got %v %+v %v", okFire, unmet, err)
	}

	// Dynamic transition resolving to undeclared state returns ErrInvalidTarget, then valid dynamic target succeeds.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runner.Fire(uctx, doc, trigRoute); !errors.Is(err, statemachine.ErrInvalidTarget) {
			t.Fatalf("expected ErrInvalidTarget, got %v", err)
		}
		doc.Urgent = true
		tr, err := runner.Fire(uctx, doc, trigRoute)
		if err != nil || tr.To != stateApproved || doc.State != stateApproved {
			t.Fatalf("expected dynamic route to approved, got %+v %v", tr, err)
		}
		// Unconfigured trigger -> TransitionError with empty UnmetGuards.
		if _, err := runner.Fire(uctx, doc, trigSubmit); !errors.Is(err, statemachine.ErrTransitionNotPermitted) {
			t.Fatalf("expected ErrTransitionNotPermitted, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunnerRevertOnHookFailure(t *testing.T) {
	boom := errors.New("boom")
	def, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("rev", func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s }).
		Initial(stateDraft).
		WithEntityID(func(o *orderDoc) string { return o.ID }).
		WithTenantID(func(o *orderDoc) string { return o.Tenant }).
		State(stateDraft).
		Permit(trigSubmit, stateReview).
		State(stateReview).
		OnEntry(func(context.Context, statemachine.Transition[*orderDoc, docState, docTrigger]) error {
			return boom
		}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	runner, _ := statemachine.NewRunner(def, statemachine.WithAuthorizer[*orderDoc, docState, docTrigger](policy.Authorizer(fakeAuth{})))
	mgr, _ := newUOWManager(t, nil)
	ctx := scopedCtx(t, "t1", "u1")
	doc := &orderDoc{ID: "d1", Tenant: "t1", State: stateDraft}
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runner.Fire(uctx, doc, trigSubmit); !errors.Is(err, boom) {
			t.Fatalf("expected boom, got %v", err)
		}
		if doc.State != stateDraft {
			t.Fatalf("expected state reverted to draft, got %s", doc.State)
		}
		return nil
	})
}

type altEntity struct {
	id, tenant string
	state      docState
}

func (a altEntity) EntityID() string { return a.id }
func (a altEntity) TenantID() string { return a.tenant }

type errBus struct{ err error }

func (b errBus) Enqueue(context.Context, any) error { return b.err }

func TestRunnerAdditionalErrorPaths(t *testing.T) {
	guardErr := errors.New("guard-db-err")
	exitErr := errors.New("exit-err")
	actErr := errors.New("act-err")
	hookErr := errors.New("hook-err")
	dynErr := errors.New("dyn-err")
	busErr := errors.New("bus-err")

	def, err := statemachine.NewBuilder[*altEntity, docState, docTrigger]("alt", func(a *altEntity) docState { return a.state }, func(a *altEntity, s docState) { a.state = s }).
		Initial(stateDraft).
		State(stateDraft).
		OnExit(func(_ context.Context, tr statemachine.Transition[*altEntity, docState, docTrigger]) error {
			if tr.Trigger == trigReject {
				return exitErr
			}
			return nil
		}).
		Permit(trigReject, stateRejected).
		Permit(trigSubmit, stateReview,
			statemachine.WithGuard[*altEntity, docState, docTrigger]("", func(_ context.Context, a *altEntity) (statemachine.GuardResult, error) {
				if a.id == "err" {
					return statemachine.GuardResult{}, guardErr
				}
				if a.id == "fail" {
					return statemachine.GuardResult{OK: false}, nil
				}
				return statemachine.GuardOK(), nil
			}),
			statemachine.WithAction[*altEntity, docState, docTrigger](func(_ context.Context, tr statemachine.Transition[*altEntity, docState, docTrigger]) error {
				if tr.Entity.id == "act-err" {
					return actErr
				}
				return nil
			}),
		).
		PermitDynamic(trigRoute, func(_ context.Context, a *altEntity) (docState, error) {
			return "", dynErr
		}).
		InternalTransition(trigTouch, func(_ context.Context, a *altEntity) error {
			return actErr
		}).
		Ignore(trigNoop).
		State(stateReview).
		State(stateRejected).
		Build()
	if err != nil {
		t.Fatal(err)
	}

	runner, _ := statemachine.NewRunner(def,
		statemachine.WithOnTransition[*altEntity, docState, docTrigger](func(_ context.Context, tr statemachine.Transition[*altEntity, docState, docTrigger]) error {
			if tr.Entity.id == "hook-err" {
				return hookErr
			}
			return nil
		}),
		statemachine.WithLocalBus[*altEntity, docState, docTrigger](errBus{err: busErr}),
	)

	ctx := scopedCtx(t, "t1", "u1")
	if _, _, err := runner.CanFire(nil, &altEntity{}, trigSubmit); !errors.Is(err, statemachine.ErrBoundary) {
		t.Fatal(err)
	}
	if _, err := runner.PermittedTriggers(nil, &altEntity{}); !errors.Is(err, statemachine.ErrBoundary) {
		t.Fatal(err)
	}
	if ok, _, err := runner.CanFire(ctx, &altEntity{state: stateOrphan}, trigSubmit); err != nil || ok {
		t.Fatalf("unknown state CanFire: %v %v", ok, err)
	}
	if list, err := runner.PermittedTriggers(ctx, &altEntity{state: stateOrphan}); err != nil || len(list) != 0 {
		t.Fatalf("unknown state PermittedTriggers: %v %v", list, err)
	}
	if ok, _, err := runner.CanFire(ctx, &altEntity{state: stateDraft}, trigNoop); err != nil || !ok {
		t.Fatalf("ignore CanFire: %v %v", ok, err)
	}
	if _, _, err := runner.CanFire(ctx, &altEntity{id: "err", state: stateDraft}, trigSubmit); !errors.Is(err, guardErr) {
		t.Fatalf("guard err CanFire: %v", err)
	}
	if _, err := runner.PermittedTriggers(ctx, &altEntity{id: "err", state: stateDraft}); !errors.Is(err, guardErr) {
		t.Fatalf("guard err PermittedTriggers: %v", err)
	}
	if list, err := runner.PermittedTriggers(ctx, &altEntity{id: "ok", state: stateDraft}); err != nil || len(list) < 3 {
		t.Fatalf("PermittedTriggers ok: %+v %v", list, err)
	}

	mgr, _ := newUOWManager(t, nil)
	// Each failure is independent. A failed transition can block its whole root.
	fire := func(entity *altEntity, trigger docTrigger) error {
		var result error
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
			_, result = runner.Fire(uctx, entity, trigger)
			return result
		})
		if result == nil {
			return err
		}
		return result
	}
	if err := fire(&altEntity{tenant: "t1", state: stateOrphan}, trigSubmit); !errors.Is(err, statemachine.ErrTransitionNotPermitted) {
		t.Fatalf("unknown state Fire: %v", err)
	}
	if err := fire(&altEntity{id: "err", tenant: "t1", state: stateDraft}, trigSubmit); !errors.Is(err, guardErr) {
		t.Fatalf("guard err Fire: %v", err)
	}
	if err := fire(&altEntity{id: "fail", tenant: "t1", state: stateDraft}, trigSubmit); !errors.Is(err, statemachine.ErrTransitionNotPermitted) {
		t.Fatalf("guard fail Fire: %v", err)
	}
	if err := fire(&altEntity{id: "ok", tenant: "t1", state: stateDraft}, trigTouch); !errors.Is(err, actErr) {
		t.Fatalf("internal err Fire: %v", err)
	}
	if err := fire(&altEntity{id: "ok", tenant: "t1", state: stateDraft}, trigRoute); !errors.Is(err, dynErr) {
		t.Fatalf("dyn err Fire: %v", err)
	}
	if err := fire(&altEntity{id: "ok", tenant: "t1", state: stateDraft}, trigReject); !errors.Is(err, exitErr) {
		t.Fatalf("exit err Fire: %v", err)
	}
	if err := fire(&altEntity{id: "act-err", tenant: "t1", state: stateDraft}, trigSubmit); !errors.Is(err, actErr) {
		t.Fatalf("action err Fire: %v", err)
	}
	if err := fire(&altEntity{id: "hook-err", tenant: "t1", state: stateDraft}, trigSubmit); !errors.Is(err, hookErr) {
		t.Fatalf("hook err Fire: %v", err)
	}
	if err := fire(&altEntity{id: "ok", tenant: "t1", state: stateDraft}, trigSubmit); !errors.Is(err, busErr) {
		t.Fatalf("bus err Fire: %v", err)
	}
}

type customErrAuth struct {
	fn func(ctx context.Context, perm string) error
}

func (a customErrAuth) Authorize(ctx context.Context, perm string) error { return a.fn(ctx, perm) }

func TestSM1TenantFailClosedAuthInfraAndUOWFail(t *testing.T) {
	// 1. Explicit WithTenantID rejects empty tenant on Fire, CanFire, PermittedTriggers.
	def, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("strict-tenant",
		func(o *orderDoc) docState { return o.State },
		func(o *orderDoc, s docState) { o.State = s },
	).
		WithTenantID(func(o *orderDoc) string { return o.Tenant }).
		Initial(stateDraft).
		State(stateDraft).
		Permit(trigSubmit, stateReview).
		State(stateReview).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	runner, err := statemachine.NewRunner(def)
	if err != nil {
		t.Fatal(err)
	}
	ctx := scopedCtx(t, "t1", "u1")
	emptyTenantDoc := &orderDoc{ID: "d0", Tenant: "", State: stateDraft}
	foreignDoc := &orderDoc{ID: "d2", Tenant: "t2", State: stateDraft}

	if _, _, err := runner.CanFire(ctx, emptyTenantDoc, trigSubmit); !errors.Is(err, statemachine.ErrTenantMismatch) {
		t.Fatalf("CanFire empty tenant expected ErrTenantMismatch, got %v", err)
	}
	if _, err := runner.PermittedTriggers(ctx, emptyTenantDoc); !errors.Is(err, statemachine.ErrTenantMismatch) {
		t.Fatalf("PermittedTriggers empty tenant expected ErrTenantMismatch, got %v", err)
	}
	if _, _, err := runner.CanFire(ctx, foreignDoc, trigSubmit); !errors.Is(err, statemachine.ErrTenantMismatch) {
		t.Fatalf("CanFire foreign tenant expected ErrTenantMismatch, got %v", err)
	}
	if _, err := runner.PermittedTriggers(ctx, foreignDoc); !errors.Is(err, statemachine.ErrTenantMismatch) {
		t.Fatalf("PermittedTriggers foreign tenant expected ErrTenantMismatch, got %v", err)
	}
	if _, _, err := runner.CanFire(context.Background(), &orderDoc{ID: "d1", Tenant: "t1", State: stateDraft}, trigSubmit); !errors.Is(err, statemachine.ErrTenantMismatch) {
		t.Fatalf("CanFire unscoped expected ErrTenantMismatch, got %v", err)
	}
	mgr, _ := newUOWManager(t, nil)
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runner.Fire(uctx, emptyTenantDoc, trigSubmit); !errors.Is(err, statemachine.ErrTenantMismatch) {
			t.Fatalf("Fire empty tenant expected ErrTenantMismatch, got %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. checkRule: sanitized permission denied reason + infra error stops fallback rule.
	infraErr := errors.New("policy db unreachable")
	fallbackCalled := false
	defFallback, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("fb",
		func(o *orderDoc) docState { return o.State },
		func(o *orderDoc, s docState) { o.State = s },
	).
		Initial(stateDraft).
		State(stateDraft).
		Permit(trigSubmit, stateReview, statemachine.RequirePermission[*orderDoc, docState, docTrigger]("docs.submit")).
		Permit(trigSubmit, stateApproved, statemachine.WithGuard[*orderDoc, docState, docTrigger]("fb_guard", func(context.Context, *orderDoc) (statemachine.GuardResult, error) {
			fallbackCalled = true
			return statemachine.GuardOK(), nil
		})).
		State(stateReview).
		State(stateApproved).
		Build()
	if err != nil {
		t.Fatal(err)
	}

	// Wrapped ErrDenied must be sanitized so secret detail never leaks.
	sanitizedRunner, _ := statemachine.NewRunner(defFallback, statemachine.WithAuthorizer[*orderDoc, docState, docTrigger](customErrAuth{
		fn: func(context.Context, string) error {
			return errors.Join(scope.ErrDenied, errors.New("secret-internal-role-dump"))
		},
	}))
	// Test with single-rule machine to inspect unmet guard reason cleanly.
	defSinglePerm, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("sp",
		func(o *orderDoc) docState { return o.State },
		func(o *orderDoc, s docState) { o.State = s },
	).Initial(stateDraft).State(stateDraft).
		Permit(trigSubmit, stateReview, statemachine.RequirePermission[*orderDoc, docState, docTrigger]("docs.submit")).
		State(stateReview).Build()
	singleRunner, _ := statemachine.NewRunner(defSinglePerm, statemachine.WithAuthorizer[*orderDoc, docState, docTrigger](customErrAuth{
		fn: func(context.Context, string) error {
			return errors.Join(scope.ErrDenied, errors.New("secret-internal-role-dump"))
		},
	}))
	ok, unmet, err := singleRunner.CanFire(ctx, &orderDoc{Tenant: "t1", State: stateDraft}, trigSubmit)
	if err != nil || ok || len(unmet) != 1 || unmet[0].Reason != "permission denied" || strings.Contains(unmet[0].Reason, "secret") {
		t.Fatalf("expected sanitized permission denied, got ok=%v unmet=%+v err=%v", ok, unmet, err)
	}
	_ = sanitizedRunner

	// Infra error must propagate immediately without invoking fallback rule!
	infraRunner, _ := statemachine.NewRunner(defFallback, statemachine.WithAuthorizer[*orderDoc, docState, docTrigger](customErrAuth{
		fn: func(context.Context, string) error { return infraErr },
	}))
	doc := &orderDoc{ID: "d1", Tenant: "t1", State: stateDraft}
	if _, _, err := infraRunner.CanFire(ctx, doc, trigSubmit); !errors.Is(err, infraErr) || fallbackCalled {
		t.Fatalf("CanFire infra err=%v fallbackCalled=%v", err, fallbackCalled)
	}
	if _, err := infraRunner.PermittedTriggers(ctx, doc); !errors.Is(err, infraErr) || fallbackCalled {
		t.Fatalf("PermittedTriggers infra err=%v fallbackCalled=%v", err, fallbackCalled)
	}
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := infraRunner.Fire(uctx, doc, trigSubmit); !errors.Is(err, infraErr) || fallbackCalled {
			t.Fatalf("Fire infra err=%v fallbackCalled=%v", err, fallbackCalled)
		}
		return nil
	})

	// 3. Every hook/action/enqueue error poisons UOW via uow.Fail even if callback returns nil!
	boom := errors.New("hook-failure")
	cases := []struct {
		name  string
		build func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger)
	}{
		{
			name: "onExit",
			build: func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger) {
				d, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("m",
					func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s },
				).Initial(stateDraft).State(stateDraft).
					OnExit(func(context.Context, statemachine.Transition[*orderDoc, docState, docTrigger]) error { return boom }).
					Permit(trigSubmit, stateReview).State(stateReview).Build()
				r, _ := statemachine.NewRunner(d)
				return r, trigSubmit
			},
		},
		{
			name: "transAction",
			build: func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger) {
				d, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("m",
					func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s },
				).Initial(stateDraft).State(stateDraft).
					Permit(trigSubmit, stateReview, statemachine.WithAction[*orderDoc, docState, docTrigger](func(context.Context, statemachine.Transition[*orderDoc, docState, docTrigger]) error { return boom })).
					State(stateReview).Build()
				r, _ := statemachine.NewRunner(d)
				return r, trigSubmit
			},
		},
		{
			name: "onEntry",
			build: func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger) {
				d, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("m",
					func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s },
				).Initial(stateDraft).State(stateDraft).Permit(trigSubmit, stateReview).
					State(stateReview).OnEntry(func(context.Context, statemachine.Transition[*orderDoc, docState, docTrigger]) error { return boom }).Build()
				r, _ := statemachine.NewRunner(d)
				return r, trigSubmit
			},
		},
		{
			name: "onTransition",
			build: func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger) {
				d, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("m",
					func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s },
				).Initial(stateDraft).State(stateDraft).Permit(trigSubmit, stateReview).State(stateReview).Build()
				r, _ := statemachine.NewRunner(d, statemachine.WithOnTransition[*orderDoc, docState, docTrigger](func(context.Context, statemachine.Transition[*orderDoc, docState, docTrigger]) error { return boom }))
				return r, trigSubmit
			},
		},
		{
			name: "localBusEnqueue",
			build: func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger) {
				d, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("m",
					func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s },
				).Initial(stateDraft).State(stateDraft).Permit(trigSubmit, stateReview).State(stateReview).Build()
				r, _ := statemachine.NewRunner(d, statemachine.WithLocalBus[*orderDoc, docState, docTrigger](errBus{err: boom}))
				return r, trigSubmit
			},
		},
		{
			name: "internalAction",
			build: func() (*statemachine.Runner[*orderDoc, docState, docTrigger], docTrigger) {
				d, _ := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("m",
					func(o *orderDoc) docState { return o.State }, func(o *orderDoc, s docState) { o.State = s },
				).Initial(stateDraft).State(stateDraft).
					InternalTransition(trigTouch, func(context.Context, *orderDoc) error { return boom }).Build()
				r, _ := statemachine.NewRunner(d)
				return r, trigTouch
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, trig := tc.build()
			m, res := newUOWManager(t, nil)
			d := &orderDoc{ID: "d1", Tenant: "t1", State: stateDraft}
			wErr := m.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
				if _, err := r.Fire(uctx, d, trig); !errors.Is(err, boom) {
					t.Fatalf("expected boom, got %v", err)
				}
				return nil // swallow error: UOW MUST STILL ROLL BACK!
			})
			if !errors.Is(wErr, uow.ErrRollbackOnly) {
				t.Fatalf("expected uow.ErrRollbackOnly, got %v", wErr)
			}
			if res.tx.committed || !res.tx.rolledBack {
				t.Fatalf("expected tx rolled back (committed=%v rolledBack=%v)", res.tx.committed, res.tx.rolledBack)
			}
			if d.State != stateDraft {
				t.Fatalf("expected state reverted to draft, got %s", d.State)
			}
		})
	}
}

func TestSM2BuildGraphValidation(t *testing.T) {
	// InternalTransition with WithAction must be rejected.
	_, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("int-act",
		func(o *orderDoc) docState { return o.State },
		func(o *orderDoc, s docState) { o.State = s },
	).
		Initial(stateDraft).
		State(stateDraft).
		InternalTransition(trigTouch, func(context.Context, *orderDoc) error { return nil },
			statemachine.WithAction[*orderDoc, docState, docTrigger](func(context.Context, statemachine.Transition[*orderDoc, docState, docTrigger]) error { return nil }),
		).
		Build()
	if !errors.Is(err, statemachine.ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph for internal transition with WithAction, got %v", err)
	}

	// Guarded rule declared after an unguarded rule for same (state, trigger) must be rejected.
	_, err = statemachine.NewBuilder[*orderDoc, docState, docTrigger]("shadowed",
		func(o *orderDoc) docState { return o.State },
		func(o *orderDoc, s docState) { o.State = s },
	).
		Initial(stateDraft).
		State(stateDraft).
		Permit(trigSubmit, stateReview).
		Permit(trigSubmit, stateApproved, statemachine.WithSyncGuard[*orderDoc, docState, docTrigger]("g", func(*orderDoc) statemachine.GuardResult { return statemachine.GuardOK() })).
		State(stateReview).
		State(stateApproved).
		Build()
	if !errors.Is(err, statemachine.ErrInvalidGraph) {
		t.Fatalf("expected ErrInvalidGraph for guarded rule after unguarded rule, got %v", err)
	}

	// Guarded rule followed by unguarded fallback rule is valid!
	if _, err := statemachine.NewBuilder[*orderDoc, docState, docTrigger]("guarded-then-fallback",
		func(o *orderDoc) docState { return o.State },
		func(o *orderDoc, s docState) { o.State = s },
	).
		Initial(stateDraft).
		State(stateDraft).
		Permit(trigSubmit, stateApproved, statemachine.WithSyncGuard[*orderDoc, docState, docTrigger]("g", func(*orderDoc) statemachine.GuardResult { return statemachine.GuardOK() })).
		Permit(trigSubmit, stateReview).
		State(stateReview).
		State(stateApproved).
		Build(); err != nil {
		t.Fatalf("expected guarded + fallback to succeed, got %v", err)
	}
}
