package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testScopeProvider struct {
	kinds []string
}

func (p testScopeProvider) Kinds() []string { return p.kinds }
func (p testScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "rev-1"}, nil
}
func (p testScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func orgScopedCtx(t *testing.T, tenantID, kind, scopeID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
		},
		testScopeProvider{kinds: []string{"tenant", "org.enterprise", "org.organization"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: kind, ID: scopeID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

// spyUOW wraps a real UnitOfWorkManager and records observed access modes.
type spyUOW struct {
	inner     uow.UnitOfWorkManager
	mu        sync.Mutex
	readOnly  int
	readWrite int
}

func (s *spyUOW) Within(ctx context.Context, opts uow.Options, fn func(context.Context) error) error {
	s.mu.Lock()
	if opts.Mode == uow.ReadOnly {
		s.readOnly++
	} else if opts.Mode == uow.ReadWrite {
		s.readWrite++
	}
	s.mu.Unlock()
	return s.inner.Within(ctx, opts, fn)
}

func (s *spyUOW) Current(ctx context.Context) (uow.Scope, bool) {
	return s.inner.Current(ctx)
}

// faultStore wraps a workflow.Store to inject deterministic failures on selected methods.
type faultStore struct {
	workflow.Store
	getInstanceErr error
	deleteSubsErr  error
	insertErrErr   error
	updateErr      error
	consumeErr     error
	findSubsErr    error
	upsertSubErr   error
	listDueErr     error
}

func (f *faultStore) GetInstance(ctx context.Context, tenantID, instanceID string) (workflow.Instance, bool, error) {
	if f.getInstanceErr != nil {
		return workflow.Instance{}, false, f.getInstanceErr
	}
	return f.Store.GetInstance(ctx, tenantID, instanceID)
}

func (f *faultStore) DeleteSubscriptionsForInstance(ctx context.Context, tenantID, instanceID string) error {
	if f.deleteSubsErr != nil {
		return f.deleteSubsErr
	}
	return f.Store.DeleteSubscriptionsForInstance(ctx, tenantID, instanceID)
}

func (f *faultStore) InsertError(ctx context.Context, rec workflow.ErrorRecord) error {
	if f.insertErrErr != nil {
		return f.insertErrErr
	}
	return f.Store.InsertError(ctx, rec)
}

func (f *faultStore) UpdateInstance(ctx context.Context, inst workflow.Instance, expectedVersion int64) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	return f.Store.UpdateInstance(ctx, inst, expectedVersion)
}

func (f *faultStore) ConsumeUnconsumedEvent(ctx context.Context, tenantID, eventName, eventKey string, consumedAt time.Time) (workflow.EventRecord, bool, error) {
	if f.consumeErr != nil {
		return workflow.EventRecord{}, false, f.consumeErr
	}
	return f.Store.ConsumeUnconsumedEvent(ctx, tenantID, eventName, eventKey, consumedAt)
}

func (f *faultStore) FindSubscriptions(ctx context.Context, tenantID, eventName, eventKey string) ([]workflow.Subscription, error) {
	if f.findSubsErr != nil {
		return nil, f.findSubsErr
	}
	return f.Store.FindSubscriptions(ctx, tenantID, eventName, eventKey)
}

func (f *faultStore) UpsertSubscription(ctx context.Context, sub workflow.Subscription) error {
	if f.upsertSubErr != nil {
		return f.upsertSubErr
	}
	return f.Store.UpsertSubscription(ctx, sub)
}

func (f *faultStore) ListDueInstances(ctx context.Context, now time.Time, limit int) ([]workflow.Instance, error) {
	if f.listDueErr != nil {
		return nil, f.listDueErr
	}
	return f.Store.ListDueInstances(ctx, now, limit)
}

func TestW1_SuspendResumeDoesNotBypassWaitForEventOrWaitUntil(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	curNow := base
	eng, err := workflow.NewEngine(st,
		workflow.WithUOWManager(mgr),
		workflow.WithClock(clock.Func(func() time.Time { return curNow })),
	)
	if err != nil {
		t.Fatal(err)
	}

	var eventPayloadSeen string
	var afterTimerRan bool
	def := workflow.NewDefinition("w1_wf").
		WaitForEvent("wait_ev", "order.approved", func(sc *workflow.StepContext) string { return sc.InstanceID }).
		Step("after_ev", func(_ context.Context, sc *workflow.StepContext) error {
			eventPayloadSeen = string(sc.EventPayload)
			return nil
		}).
		WaitUntil("wait_timer", func(*workflow.StepContext) time.Duration { return 10 * time.Minute }).
		Step("after_timer", func(_ context.Context, _ *workflow.StepContext) error {
			afterTimerRan = true
			return nil
		})
	if err := eng.Register(def); err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1")
	inst, err := eng.Start(ctx, "w1_wf", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Enter wait_ev -> StatusWaiting.
	inst, err = eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || inst.Status != workflow.StatusWaiting || inst.NextWakeAt != nil {
		t.Fatalf("expected StatusWaiting on wait_ev, got %+v %v", inst, err)
	}

	// Suspend + Resume WITHOUT event -> MUST stay StatusWaiting (NextWakeAt == nil) and NOT advance!
	if err := eng.Suspend(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := eng.Resume(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	resumed, err := eng.Get(ctx, inst.ID)
	if err != nil || resumed.Status != workflow.StatusWaiting || resumed.NextWakeAt != nil {
		t.Fatalf("expected restored StatusWaiting/nil wake after Resume, got %+v %v", resumed, err)
	}
	stepped, err := eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || stepped.Status != workflow.StatusWaiting || stepped.CurrentStep != "wait_ev" {
		t.Fatalf("Suspend+Resume bypassed WaitForEvent! got %+v %v", stepped, err)
	}

	// Even if a corrupt/external writer forces StatusRunning without EventReceivedStep,
	// StepOnce MUST NOT advance wait_ev and must repair back to StatusWaiting!
	corrupt := stepped
	corrupt.Status = workflow.StatusRunning
	corrupt.NextWakeAt = &curNow
	corrupt.Version++
	if err := st.UpdateInstance(ctx, corrupt, stepped.Version); err != nil {
		t.Fatal(err)
	}
	repaired, err := eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || repaired.Status != workflow.StatusWaiting || repaired.CurrentStep != "wait_ev" || repaired.NextWakeAt != nil {
		t.Fatalf("expected repair to StatusWaiting without advancing, got %+v %v", repaired, err)
	}

	// Suspend -> PublishEvent while suspended -> event MUST stay unconsumed (woken == 0),
	// then Resume consumes the buffered event and advances!
	if err := eng.Suspend(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	woken, err := eng.PublishEvent(ctx, "order.approved", inst.ID, map[string]string{"by": "alice"})
	if err != nil || woken != 0 {
		t.Fatalf("expected woken=0 while suspended, got woken=%d err=%v", woken, err)
	}
	if err := eng.Resume(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	afterResume, err := eng.Get(ctx, inst.ID)
	if err != nil || afterResume.Status != workflow.StatusRunning {
		t.Fatalf("expected StatusRunning after Resume consumed buffered event, got %+v %v", afterResume, err)
	}
	inst, err = eng.StepOnce(ctx, "t1", inst.ID) // wait_ev advances -> after_ev
	if err != nil || inst.CurrentStep != "after_ev" {
		t.Fatalf("expected after_ev, got %+v %v", inst, err)
	}
	inst, err = eng.StepOnce(ctx, "t1", inst.ID) // after_ev -> wait_timer
	if err != nil || inst.CurrentStep != "wait_timer" || eventPayloadSeen != `{"by":"alice"}` {
		t.Fatalf("expected payload seen and wait_timer, got %+v payload=%q err=%v", inst, eventPayloadSeen, err)
	}

	// Enter wait_timer (10m deadline at base+10m).
	inst, err = eng.StepOnce(ctx, "t1", inst.ID)
	expectedFire := base.Add(10 * time.Minute)
	if err != nil || inst.Status != workflow.StatusWaiting || inst.NextWakeAt == nil || !inst.NextWakeAt.Equal(expectedFire) {
		t.Fatalf("expected waiting timer until %v, got %+v %v", expectedFire, inst, err)
	}

	// Suspend at base+2m, Resume at base+3m -> MUST preserve StatusWaiting and NextWakeAt == base+10m!
	curNow = base.Add(2 * time.Minute)
	if err := eng.Suspend(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	suspTimer, err := eng.Get(ctx, inst.ID)
	if err != nil || suspTimer.Status != workflow.StatusSuspended || suspTimer.NextWakeAt == nil || !suspTimer.NextWakeAt.Equal(expectedFire) {
		t.Fatalf("Suspend must preserve NextWakeAt, got %+v %v", suspTimer, err)
	}
	curNow = base.Add(3 * time.Minute)
	if err := eng.Resume(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	resTimer, err := eng.Get(ctx, inst.ID)
	if err != nil || resTimer.Status != workflow.StatusWaiting || resTimer.NextWakeAt == nil || !resTimer.NextWakeAt.Equal(expectedFire) {
		t.Fatalf("Resume must restore StatusWaiting with preserved TimerFireAt=%v, got %+v %v", expectedFire, resTimer, err)
	}
	// Stepping at base+5m must NOT advance!
	curNow = base.Add(5 * time.Minute)
	stillWaiting, err := eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || stillWaiting.Status != workflow.StatusWaiting || stillWaiting.CurrentStep != "wait_timer" || afterTimerRan {
		t.Fatalf("Suspend+Resume bypassed WaitUntil! got %+v %v", stillWaiting, err)
	}

	// Even if forced to StatusRunning before TimerFireAt, StepOnce MUST NOT advance and repairs to StatusWaiting!
	corruptTimer := stillWaiting
	corruptTimer.Status = workflow.StatusRunning
	corruptTimer.NextWakeAt = &curNow
	corruptTimer.Version++
	if err := st.UpdateInstance(ctx, corruptTimer, stillWaiting.Version); err != nil {
		t.Fatal(err)
	}
	repairedTimer, err := eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || repairedTimer.Status != workflow.StatusWaiting || !repairedTimer.NextWakeAt.Equal(expectedFire) || afterTimerRan {
		t.Fatalf("expected repaired StatusWaiting with TimerFireAt, got %+v %v", repairedTimer, err)
	}

	// Advance clock past base+10m -> completes cleanly!
	curNow = base.Add(11 * time.Minute)
	inst, err = eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || inst.CurrentStep != "after_timer" {
		t.Fatalf("expected after_timer after deadline, got %+v %v", inst, err)
	}
	inst, err = eng.StepOnce(ctx, "t1", inst.ID)
	if err != nil || inst.Status != workflow.StatusCompleted || !afterTimerRan {
		t.Fatalf("expected Completed, got %+v ran=%v err=%v", inst, afterTimerRan, err)
	}
}

func TestW2_StepOnceConflictDoesNotMutateOrCallHandleStepFailure(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	eng, err := workflow.NewEngine(st, workflow.WithUOWManager(mgr), workflow.WithRetryPolicy(0, time.Second))
	if err != nil {
		t.Fatal(err)
	}
	ctrlEng, err := workflow.NewEngine(st)
	if err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1")
	var compCalled bool
	var triggerConflict bool
	def := workflow.NewDefinition("w2_conflict").
		Step("s1", func(_ context.Context, sc *workflow.StepContext) error {
			return sc.SetData(map[string]string{"v": "s1"})
		}).
		Compensate("s1", func(_ context.Context, _ *workflow.StepContext) error {
			compCalled = true
			return nil
		}).
		Step("s2", func(_ context.Context, sc *workflow.StepContext) error {
			_ = sc.SetData(map[string]string{"v": "mutated-in-tx"})
			if triggerConflict {
				// Simulate concurrent control-plane Suspend bumping version outside this tx
				// (using a separate control-plane engine so we don't re-enter SQLite's in-process writeSem).
				if err := ctrlEng.Suspend(ctx, sc.InstanceID); err != nil {
					return err
				}
			}
			return nil
		})
	if err := eng.Register(def); err != nil {
		t.Fatal(err)
	}

	inst, err := eng.Start(ctx, "w2_conflict", map[string]string{"v": "init"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err = eng.StepOnce(ctx, "t1", inst.ID) // s1 succeeds
	if err != nil || inst.CurrentStep != "s2" {
		t.Fatalf("s1: %+v %v", inst, err)
	}

	// Trigger concurrent Suspend during s2 -> UpdateInstance hits ErrConflict!
	triggerConflict = true
	_, err = eng.StepOnce(ctx, "t1", inst.ID)
	if !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	if compCalled {
		t.Fatal("ErrConflict must NOT trigger handleStepFailure / compensation")
	}
	errs, err := st.ListErrors(ctx, "t1", inst.ID)
	if err != nil || len(errs) != 0 {
		t.Fatalf("ErrConflict must NOT record ErrorRecord, got %+v %v", errs, err)
	}
	got, err := eng.Get(ctx, inst.ID)
	if err != nil || got.Status != workflow.StatusSuspended || got.RetryCount != 0 {
		t.Fatalf("instance must remain StatusSuspended with RetryCount=0, got %+v %v", got, err)
	}
	// Outer state must NOT have been mutated by failed tx.
	if got.CurrentStep != "s2" {
		t.Fatalf("expected step s2 preserved, got %+v", got)
	}

	// Also verify rollback immutability when step fails after mutating sc.Data!
	var step2CompCalled bool
	defRollback := workflow.NewDefinition("w2_rollback").
		Step("a", func(_ context.Context, sc *workflow.StepContext) error {
			return sc.SetData(map[string]string{"k": "from_a"})
		}).
		Step("b", func(_ context.Context, sc *workflow.StepContext) error {
			_ = sc.SetData(map[string]string{"k": "dirty_from_b"})
			return errors.New("b failed")
		}).
		Compensate("b", func(_ context.Context, _ *workflow.StepContext) error {
			step2CompCalled = true
			return nil
		})
	_ = eng.Register(defRollback)
	instR, _ := eng.Start(ctx, "w2_rollback", nil)
	_, _ = eng.StepOnce(ctx, "t1", instR.ID) // a succeeds
	instR, err = eng.StepOnce(ctx, "t1", instR.ID)
	if err == nil || instR.Status != workflow.StatusFailed || step2CompCalled {
		t.Fatalf("rolled-back step must not be compensated: inst=%+v comp=%v err=%v", instR, step2CompCalled, err)
	}
	var stObj struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(instR.StateJSON), &stObj); err != nil || stObj.Data["k"] != "from_a" {
		t.Fatalf("outer state mutated on rollback: %s err=%v", instR.StateJSON, err)
	}
}

func TestW3_StepOnceCrossTenantAndCrossScopeDenied(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	engNoBinder, err := workflow.NewEngine(st, workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	def := workflow.NewDefinition("w3_scope").
		Step("s1", func(_ context.Context, _ *workflow.StepContext) error { return nil })
	_ = engNoBinder.Register(def)

	ctxOrgA := orgScopedCtx(t, "t1", "org.organization", "org-a")
	ctxOrgB := orgScopedCtx(t, "t1", "org.organization", "org-b")
	ctxT2 := scopedCtx(t, "t2")

	instA, err := engNoBinder.Start(ctxOrgA, "w3_scope", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Cross-tenant caller -> ErrDenied.
	if _, err := engNoBinder.StepOnce(ctxT2, "t1", instA.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied for cross-tenant StepOnce, got %v", err)
	}
	// Same-tenant, different-scope caller -> ErrDenied.
	if _, err := engNoBinder.StepOnce(ctxOrgB, "t1", instA.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied for cross-scope StepOnce, got %v", err)
	}
	// Unscoped caller with nil ScopeBinder -> ErrDenied (fail closed).
	if _, err := engNoBinder.StepOnce(context.Background(), "t1", instA.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied when scopeBinder is nil, got %v", err)
	}

	// Buggy ScopeBinder returning wrong ScopeRef -> ErrDenied.
	engWrongBinder, _ := workflow.NewEngine(st, workflow.WithUOWManager(mgr),
		workflow.WithScopeBinder(func(_ context.Context, _ scope.ScopeRef) (context.Context, error) {
			return ctxOrgB, nil
		}),
	)
	_ = engWrongBinder.Register(def)
	if _, err := engWrongBinder.StepOnce(context.Background(), "t1", instA.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied when scopeBinder binds wrong ref, got %v", err)
	}

	// ScopeBinder returning error -> propagates error.
	binderErr := errors.New("authority down")
	engErrBinder, _ := workflow.NewEngine(st, workflow.WithUOWManager(mgr),
		workflow.WithScopeBinder(func(_ context.Context, _ scope.ScopeRef) (context.Context, error) {
			return nil, binderErr
		}),
	)
	_ = engErrBinder.Register(def)
	if _, err := engErrBinder.StepOnce(context.Background(), "t1", instA.ID); !errors.Is(err, binderErr) {
		t.Fatalf("expected binderErr, got %v", err)
	}

	// Exact matching scope succeeds!
	doneA, err := engNoBinder.StepOnce(ctxOrgA, "t1", instA.ID)
	if err != nil || doneA.Status != workflow.StatusCompleted {
		t.Fatalf("matching scope StepOnce failed: %+v %v", doneA, err)
	}
	// Cross-scope caller on COMPLETED instance must STILL get ErrDenied (no state leak!).
	if _, err := engNoBinder.StepOnce(ctxOrgB, "t1", instA.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied on completed cross-scope instance, got %v", err)
	}
}

func TestW4_SuspendedTenantDeferralPreservesWaitUntilAndWaitForEvent(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	curNow := base
	tenantActive := true
	var tenantCheckErr error
	eng, err := workflow.NewEngine(st,
		workflow.WithUOWManager(mgr),
		workflow.WithClock(clock.Func(func() time.Time { return curNow })),
		workflow.WithTenantActiveChecker(func(context.Context, string) (bool, error) {
			if tenantCheckErr != nil {
				return false, tenantCheckErr
			}
			return tenantActive, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	_ = eng.Register(workflow.NewDefinition("w4_timer").
		WaitUntil("t", func(*workflow.StepContext) time.Duration { return 10 * time.Minute }))
	_ = eng.Register(workflow.NewDefinition("w4_event").
		WaitForEvent("e", "ev", func(sc *workflow.StepContext) string { return sc.InstanceID }))
	_ = eng.Register(workflow.NewDefinition("w4_task").
		Step("s", func(context.Context, *workflow.StepContext) error { return nil }))

	ctx := scopedCtx(t, "t1")

	// 1. WaitUntil not-yet-due while tenant suspended -> NextWakeAt stays base+10m (NOT base+30s!).
	it, _ := eng.Start(ctx, "w4_timer", nil)
	it, err = eng.StepOnce(ctx, "t1", it.ID)
	if err != nil {
		t.Fatal(err)
	}
	origWake := *it.NextWakeAt
	tenantActive = false
	it2, err := eng.StepOnce(ctx, "t1", it.ID)
	if err != nil || it2.Version != it.Version || !it2.NextWakeAt.Equal(origWake) {
		t.Fatalf("suspended tenant overwrote WaitUntil deadline! orig=%v got=%+v err=%v", origWake, it2, err)
	}

	// Once WaitUntil IS due while tenant still suspended -> defers by deferDelay!
	curNow = base.Add(12 * time.Minute)
	it3, err := eng.StepOnce(ctx, "t1", it.ID)
	if err != nil || it3.Status != workflow.StatusWaiting || !it3.NextWakeAt.Equal(curNow.Add(30*time.Second)) {
		t.Fatalf("expected due timer deferred by 30s, got %+v %v", it3, err)
	}

	// 2. WaitForEvent waiting while tenant suspended -> NextWakeAt stays nil (NO spin!).
	tenantActive = true
	curNow = base
	ie, _ := eng.Start(ctx, "w4_event", nil)
	ie, err = eng.StepOnce(ctx, "t1", ie.ID)
	if err != nil || ie.Status != workflow.StatusWaiting || ie.NextWakeAt != nil {
		t.Fatalf("expected wait_event paused, got %+v %v", ie, err)
	}
	tenantActive = false
	ie2, err := eng.StepOnce(ctx, "t1", ie.ID)
	if err != nil || ie2.Version != ie.Version || ie2.NextWakeAt != nil {
		t.Fatalf("suspended tenant set NextWakeAt on WaitForEvent! got %+v %v", ie2, err)
	}

	// 3. Active step with existing later NextWakeAt (e.g., retry backoff in 5m) keeps the later NextWakeAt!
	ia, _ := eng.Start(ctx, "w4_task", nil)
	laterWake := curNow.Add(5 * time.Minute)
	ia.NextWakeAt = &laterWake
	ia.Version++
	if err := st.UpdateInstance(ctx, ia, 1); err != nil {
		t.Fatal(err)
	}
	ia2, err := eng.StepOnce(ctx, "t1", ia.ID)
	if err != nil || !ia2.NextWakeAt.Equal(laterWake) {
		t.Fatalf("expected later NextWakeAt=%v preserved, got %+v %v", laterWake, ia2, err)
	}

	// 4. TenantActiveChecker error propagates!
	tenantCheckErr = errors.New("tenant db down")
	if _, err := eng.StepOnce(ctx, "t1", ia.ID); !errors.Is(err, tenantCheckErr) {
		t.Fatalf("expected tenantCheckErr, got %v", err)
	}
}

func TestW5_ConcurrentPublishEventAndWaitForEventNoLostEvents(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	eng, err := workflow.NewEngine(st, workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	_ = eng.Register(workflow.NewDefinition("w5_race").
		WaitForEvent("wait", "race.ev", func(sc *workflow.StepContext) string { return sc.InstanceID }).
		Step("finish", func(_ context.Context, sc *workflow.StepContext) error {
			if len(sc.EventPayload) == 0 {
				return errors.New("missing event payload")
			}
			return nil
		}))

	ctx := scopedCtx(t, "t1")
	const iterations = 20
	for i := range iterations {
		inst, err := eng.Start(ctx, "w5_race", nil)
		if err != nil {
			t.Fatalf("iter %d Start: %v", i, err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		var stepErr, pubErr error
		go func() {
			defer wg.Done()
			_, stepErr = eng.StepOnce(ctx, "t1", inst.ID)
		}()
		go func() {
			defer wg.Done()
			_, pubErr = eng.PublishEvent(ctx, "race.ev", inst.ID, map[string]int{"i": i})
		}()
		wg.Wait()
		if stepErr != nil || pubErr != nil {
			t.Fatalf("iter %d concurrent error: step=%v pub=%v", i, stepErr, pubErr)
		}
		// Drive instance to completion — MUST complete (never stuck waiting!).
		for range 3 {
			got, err := eng.Get(ctx, inst.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status == workflow.StatusCompleted {
				break
			}
			if _, err := eng.StepOnce(ctx, "t1", inst.ID); err != nil {
				t.Fatalf("iter %d drive: %v", i, err)
			}
		}
		finalInst, err := eng.Get(ctx, inst.ID)
		if err != nil || finalInst.Status != workflow.StatusCompleted {
			t.Fatalf("iter %d lost event! stuck in %+v", i, finalInst)
		}
	}

	// PublishEvent propagates GetInstance errors instead of silently continuing.
	fs := &faultStore{Store: st}
	engFault, _ := workflow.NewEngine(fs, workflow.WithUOWManager(mgr))
	_ = engFault.Register(workflow.NewDefinition("w5_err").
		WaitForEvent("w", "err.ev", func(*workflow.StepContext) string { return "k-err" }))
	instE, _ := engFault.Start(ctx, "w5_err", nil)
	_, err = engFault.StepOnce(ctx, "t1", instE.ID)
	if err != nil {
		t.Fatal(err)
	}
	fs.getInstanceErr = errors.New("db glitch")
	if _, err := engFault.PublishEvent(ctx, "err.ev", "k-err", map[string]string{"a": "b"}); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected GetInstance error propagated, got %v", err)
	}
	fs.getInstanceErr = nil

	// PublishEvent when subscriber is no longer waiting on same event does NOT consume the event.
	_ = engFault.Terminate(ctx, instE.ID, "bye")
	// Manually insert a stale subscription pointing to terminated instance to test unconsumed preservation.
	if err := st.UpsertSubscription(ctx, workflow.Subscription{
		ID: "wfs_stale", TenantID: "t1", InstanceID: instE.ID,
		EventName: "err.ev", EventKey: "k-err", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	woken, err := engFault.PublishEvent(ctx, "err.ev", "k-err", map[string]string{"keep": "me"})
	if err != nil || woken != 0 {
		t.Fatalf("expected woken=0 on stale sub, got %d %v", woken, err)
	}
	// Because woken==0, event MUST still be unconsumed and consumable by a new waiter!
	ev, found, err := st.ConsumeUnconsumedEvent(ctx, "t1", "err.ev", "k-err", time.Now().UTC())
	if err != nil || !found || ev.PayloadJSON != `{"keep":"me"}` {
		t.Fatalf("expected unconsumed event preserved when woken=0, got %+v found=%v err=%v", ev, found, err)
	}
}

func TestW6_CompensationErrorHandlingNoDoubleCompAndReadOnlyUOW(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	spy := &spyUOW{inner: mgr}
	eng, err := workflow.NewEngine(st,
		workflow.WithUOWManager(spy),
		workflow.WithRetryPolicy(0, time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}

	var s1CompCalls, s2CompCalls atomic.Int32
	failS1Comp := true
	def := workflow.NewDefinition("w6_comp").
		Step("s1", func(context.Context, *workflow.StepContext) error { return nil }).
		Compensate("s1", func(context.Context, *workflow.StepContext) error {
			s1CompCalls.Add(1)
			if failS1Comp {
				return errors.New("s1 undo failed")
			}
			return nil
		}).
		Step("s2", func(context.Context, *workflow.StepContext) error { return nil }).
		Compensate("s2", func(context.Context, *workflow.StepContext) error {
			s2CompCalls.Add(1)
			return nil
		}).
		Step("s3", func(context.Context, *workflow.StepContext) error {
			return errors.New("s3 boom")
		})
	if err := eng.Register(def); err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1")
	inst, _ := eng.Start(ctx, "w6_comp", nil)
	_, _ = eng.StepOnce(ctx, "t1", inst.ID) // s1
	_, _ = eng.StepOnce(ctx, "t1", inst.ID) // s2

	// s3 fails -> s2 compensates (persisted in CompensatedSteps), s1 compensation fails ->
	// MUST be StatusFailed (NOT StatusCompensated!) and MUST record error for s1:compensate!
	inst, stepErr := eng.StepOnce(ctx, "t1", inst.ID)
	if stepErr == nil || inst.Status != workflow.StatusFailed {
		t.Fatalf("expected StatusFailed on partial compensation failure, got %+v err=%v", inst, stepErr)
	}
	if s2CompCalls.Load() != 1 || s1CompCalls.Load() != 1 {
		t.Fatalf("expected s2=1 s1=1 comp calls, got s2=%d s1=%d", s2CompCalls.Load(), s1CompCalls.Load())
	}
	errs, err := st.ListErrors(ctx, "t1", inst.ID)
	if err != nil || len(errs) != 2 {
		t.Fatalf("expected 2 errors (s3 + s1:compensate), got %+v %v", errs, err)
	}

	// Simulate retrying failed step after fixing s1 compensation (flip status back to running):
	// s2 MUST NOT be compensated a second time; only s1 runs -> StatusCompensated!
	failS1Comp = false
	reopened := inst
	reopened.Status = workflow.StatusRunning
	reopened.Version++
	if err := st.UpdateInstance(ctx, reopened, inst.Version); err != nil {
		t.Fatal(err)
	}
	inst2, stepErr := eng.StepOnce(ctx, "t1", inst.ID)
	if stepErr == nil || inst2.Status != workflow.StatusCompensated {
		t.Fatalf("expected StatusCompensated once remaining comp succeeds, got %+v err=%v", inst2, stepErr)
	}
	if s2CompCalls.Load() != 1 || s1CompCalls.Load() != 2 {
		t.Fatalf("double compensation detected! s2=%d (want 1) s1=%d (want 2)", s2CompCalls.Load(), s1CompCalls.Load())
	}

	// Verify Get and List use ReadOnly UOW when uowMgr is configured!
	beforeRO := spy.readOnly
	if _, err := eng.Get(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.List(ctx, workflow.ListFilter{}); err != nil {
		t.Fatal(err)
	}
	if spy.readOnly < beforeRO+2 {
		t.Fatalf("expected Get and List to open ReadOnly UOWs, before=%d after=%d", beforeRO, spy.readOnly)
	}
}

func TestW7_SameTenantDifferentScopeIsolation(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	eng, err := workflow.NewEngine(st, workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	_ = eng.Register(workflow.NewDefinition("w7_iso").
		Step("s1", func(context.Context, *workflow.StepContext) error { return nil }).
		WaitForEvent("w1", "shared.ev", func(*workflow.StepContext) string { return "same-key" }))

	ctxA := orgScopedCtx(t, "t1", "org.organization", "org-a")
	ctxB := orgScopedCtx(t, "t1", "org.organization", "org-b")

	instA, err := eng.Start(ctxA, "w7_iso", nil)
	if err != nil {
		t.Fatal(err)
	}
	instB, err := eng.Start(ctxB, "w7_iso", nil)
	if err != nil {
		t.Fatal(err)
	}

	// orgB cannot Get, List, Suspend, Resume, Terminate, or StepBack orgA's instance!
	if _, err := eng.Get(ctxB, instA.ID); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("orgB Get(instA) = %v, want ErrNotFound", err)
	}
	listB, err := eng.List(ctxB, workflow.ListFilter{})
	if err != nil || len(listB) != 1 || listB[0].ID != instB.ID {
		t.Fatalf("orgB List leaked orgA! got %+v err=%v", listB, err)
	}
	if err := eng.Suspend(ctxB, instA.ID); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("orgB Suspend(instA) = %v, want ErrNotFound", err)
	}
	if err := eng.Terminate(ctxB, instA.ID, "nope"); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("orgB Terminate(instA) = %v, want ErrNotFound", err)
	}
	if _, err := eng.StepBack(ctxB, instA.ID); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("orgB StepBack(instA) = %v, want ErrNotFound", err)
	}
	if err := eng.Suspend(ctxA, instA.ID); err != nil {
		t.Fatal(err)
	}
	if err := eng.Resume(ctxB, instA.ID); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("orgB Resume(instA) = %v, want ErrNotFound", err)
	}
	if err := eng.Resume(ctxA, instA.ID); err != nil {
		t.Fatal(err)
	}

	// Advance instA to WaitForEvent ("shared.ev", "same-key").
	_, _ = eng.StepOnce(ctxA, "t1", instA.ID) // s1
	instA, err = eng.StepOnce(ctxA, "t1", instA.ID)
	if err != nil || instA.Status != workflow.StatusWaiting {
		t.Fatalf("instA wait: %+v %v", instA, err)
	}

	// orgB publishing ("shared.ev", "same-key") in the SAME tenant MUST NOT wake orgA!
	woken, err := eng.PublishEvent(ctxB, "shared.ev", "same-key", map[string]string{"from": "orgB"})
	if err != nil || woken != 0 {
		t.Fatalf("cross-scope PublishEvent woke orgA! woken=%d err=%v", woken, err)
	}
	// orgB's pre-published event is consumed ONLY by orgB, never by orgA.
	_, _ = eng.StepOnce(ctxB, "t1", instB.ID) // s1
	instB, err = eng.StepOnce(ctxB, "t1", instB.ID)
	if err != nil || instB.Status != workflow.StatusCompleted {
		t.Fatalf("orgB should consume its own pre-published event, got %+v %v", instB, err)
	}
	stillA, err := eng.Get(ctxA, instA.ID)
	if err != nil || stillA.Status != workflow.StatusWaiting {
		t.Fatalf("instA must still be waiting, got %+v %v", stillA, err)
	}
	// orgA publishing wakes orgA!
	woken, err = eng.PublishEvent(ctxA, "shared.ev", "same-key", map[string]string{"from": "orgA"})
	if err != nil || woken != 1 {
		t.Fatalf("orgA PublishEvent expected woken=1, got %d %v", woken, err)
	}
	doneA, err := eng.StepOnce(ctxA, "t1", instA.ID)
	if err != nil || doneA.Status != workflow.StatusCompleted {
		t.Fatalf("instA complete: %+v %v", doneA, err)
	}
}

func TestW8W9W10_StepBackResetBackoffOverflowValidationTerminateAndTrim(t *testing.T) {
	// W-9: Duplicate step names & empty step names rejected by Validate().
	dupDef := workflow.NewDefinition("dup_steps").
		Step("a", func(context.Context, *workflow.StepContext) error { return nil }).
		Step("a", func(context.Context, *workflow.StepContext) error { return nil })
	if err := dupDef.Validate(); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate step names, got %v", err)
	}
	emptyStepDef := workflow.NewDefinition("empty_step").
		Step("   ", func(context.Context, *workflow.StepContext) error { return nil })
	if err := emptyStepDef.Validate(); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty step name, got %v", err)
	}

	st, mgr, cleanup := openWF(t)
	defer cleanup()

	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	eng, err := workflow.NewEngine(st,
		workflow.WithUOWManager(mgr),
		workflow.WithClock(clock.Func(func() time.Time { return base })),
		workflow.WithRetryPolicy(100, 10*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1")

	// W-8: Backoff overflow protection when RetryCount is huge (e.g. 65).
	_ = eng.Register(workflow.NewDefinition("w8_overflow").
		Step("s1", func(context.Context, *workflow.StepContext) error { return nil }).
		Step("boom", func(context.Context, *workflow.StepContext) error { return errors.New("always fails") }))
	io, _ := eng.Start(ctx, "w8_overflow", nil)
	io, _ = eng.StepOnce(ctx, "t1", io.ID) // s1 succeeds
	// Force RetryCount=65 (where 1<<65 would overflow to 0 or negative!)
	io.RetryCount = 65
	io.Version++
	if err := st.UpdateInstance(ctx, io, io.Version-1); err != nil {
		t.Fatal(err)
	}
	retried, err := eng.StepOnce(ctx, "t1", io.ID)
	if err == nil || retried.NextWakeAt == nil {
		t.Fatalf("expected retry with NextWakeAt, got %+v %v", retried, err)
	}
	if !retried.NextWakeAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("expected backoff capped at 1h (%v), got %v", base.Add(time.Hour), *retried.NextWakeAt)
	}

	// W-8: StepBack resets RetryCount=0, CompletedAt=nil, EventPayload=nil, waiting fields!
	failedInst := retried
	failedInst.Status = workflow.StatusFailed
	failedInst.CompletedAt = &base
	failedInst.Version++
	if err := st.UpdateInstance(ctx, failedInst, retried.Version); err != nil {
		t.Fatal(err)
	}
	rewound, err := eng.StepBack(ctx, io.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rewound.RetryCount != 0 || rewound.CompletedAt != nil || rewound.CurrentStep != "s1" || rewound.Status != workflow.StatusRunning {
		t.Fatalf("StepBack did not reset RetryCount/CompletedAt: %+v", rewound)
	}

	// W-10: Empty eventKey from eventKeyFn rejected with ErrInvalid.
	_ = eng.Register(workflow.NewDefinition("w10_empty_key").
		WaitForEvent("w", "ev", func(*workflow.StepContext) string { return "   " }))
	iek, _ := eng.Start(ctx, "w10_empty_key", nil)
	if _, err := eng.StepOnce(ctx, "t1", iek.ID); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty eventKey, got %v", err)
	}

	// W-10: StepOnce trims tenantID and instanceID.
	_ = eng.Register(workflow.NewDefinition("w10_trim").
		Step("done", func(context.Context, *workflow.StepContext) error { return nil }))
	itrim, _ := eng.Start(ctx, "w10_trim", nil)
	trimmed, err := eng.StepOnce(ctx, " t1 ", " "+itrim.ID+" ")
	if err != nil || trimmed.Status != workflow.StatusCompleted {
		t.Fatalf("StepOnce with padded tenantID/instanceID failed: %+v %v", trimmed, err)
	}

	// W-10: Terminate clears NextWakeAt, WaitEventName, WaitEventKey and propagates DeleteSubscriptionsForInstance error!
	_ = eng.Register(workflow.NewDefinition("w10_term").
		WaitForEvent("w", "ev", func(*workflow.StepContext) string { return "k-term" }))
	fs := &faultStore{Store: st}
	engTerm, _ := workflow.NewEngine(fs, workflow.WithUOWManager(mgr))
	_ = engTerm.Register(workflow.NewDefinition("w10_term").
		WaitForEvent("w", "ev", func(*workflow.StepContext) string { return "k-term" }))
	iterm, _ := engTerm.Start(ctx, "w10_term", nil)
	iterm, _ = engTerm.StepOnce(ctx, "t1", iterm.ID) // StatusWaiting with WaitEventName/Key
	fs.deleteSubsErr = errors.New("sub delete failed")
	if err := engTerm.Terminate(ctx, iterm.ID, "cancel"); !errors.Is(err, fs.deleteSubsErr) {
		t.Fatalf("expected Terminate to propagate DeleteSubscriptionsForInstance error, got %v", err)
	}
	fs.deleteSubsErr = nil
	if err := engTerm.Terminate(ctx, iterm.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	gotTerm, err := engTerm.Get(ctx, iterm.ID)
	if err != nil || gotTerm.Status != workflow.StatusTerminated || gotTerm.NextWakeAt != nil || gotTerm.WaitEventName != "" || gotTerm.WaitEventKey != "" {
		t.Fatalf("Terminate did not clear wait fields: %+v %v", gotTerm, err)
	}

	// W-10: Corrupted StateJSON propagates json.Unmarshal errors across Suspend, Resume, Terminate, StepOnce, StepBack, PublishEvent!
	badInst := workflow.Instance{
		ID: "wfi_badjson", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		WorkflowName: "w10_term", Status: workflow.StatusWaiting, CurrentStep: "w",
		WaitEventName: "ev", WaitEventKey: "k-bad", StateJSON: "{corrupt",
		StateFormat: workflow.StateFormatV1, Version: 1, CreatedAt: base, UpdatedAt: base,
	}
	if err := st.InsertInstance(ctx, badInst); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertSubscription(ctx, workflow.Subscription{
		ID: "wfs_bad", TenantID: "t1", InstanceID: badInst.ID,
		EventName: "ev", EventKey: "k-bad", CreatedAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	if err := engTerm.Suspend(ctx, badInst.ID); err == nil {
		t.Fatal("expected unmarshal error in Suspend")
	}
	if err := engTerm.Terminate(ctx, badInst.ID, "x"); err == nil {
		t.Fatal("expected unmarshal error in Terminate")
	}
	if _, err := engTerm.StepOnce(ctx, "t1", badInst.ID); err == nil {
		t.Fatal("expected unmarshal error in StepOnce")
	}
	if _, err := engTerm.StepBack(ctx, badInst.ID); err == nil {
		t.Fatal("expected unmarshal error in StepBack")
	}
	if _, err := engTerm.PublishEvent(ctx, "ev", "k-bad", map[string]int{"x": 1}); err == nil {
		t.Fatal("expected unmarshal error in PublishEvent")
	}
	badInst.Status = workflow.StatusSuspended
	badInst.Version = 2
	if err := st.UpdateInstance(ctx, badInst, 1); err != nil {
		t.Fatal(err)
	}
	if err := engTerm.Resume(ctx, badInst.ID); err == nil {
		t.Fatal("expected unmarshal error in Resume")
	}

	// Additional error branches for coverage: invalid args on Resume/Terminate, unknown step, lock held, PollDue error.
	if err := engTerm.Resume(nil, ""); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if err := engTerm.Resume(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := engTerm.Resume(ctx, "missing"); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if err := engTerm.Resume(ctx, gotTerm.ID); !errors.Is(err, workflow.ErrStateTransition) {
		t.Fatal(err)
	}
	if err := engTerm.Terminate(nil, "", ""); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if err := engTerm.Terminate(context.Background(), "x", ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := engTerm.Terminate(ctx, "missing", ""); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if err := engTerm.Terminate(ctx, gotTerm.ID, ""); !errors.Is(err, workflow.ErrStateTransition) {
		t.Fatal(err)
	}
	// Unknown workflow & unknown step in StepOnce.
	ghostInst := workflow.Instance{
		ID: "wfi_ghost", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		WorkflowName: "unknown_wf", Status: workflow.StatusRunning, CurrentStep: "s1",
		StateJSON: `{}`, StateFormat: workflow.StateFormatV1, Version: 1, CreatedAt: base, UpdatedAt: base,
	}
	_ = st.InsertInstance(ctx, ghostInst)
	if _, err := engTerm.StepOnce(ctx, "t1", ghostInst.ID); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unregistered workflow, got %v", err)
	}
	ghostStepInst := workflow.Instance{
		ID: "wfi_ghost_step", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		WorkflowName: "w10_term", Status: workflow.StatusRunning, CurrentStep: "no_such_step",
		StateJSON: `{}`, StateFormat: workflow.StateFormatV1, Version: 1, CreatedAt: base, UpdatedAt: base,
	}
	if err := st.InsertInstance(ctx, ghostStepInst); err != nil {
		t.Fatal(err)
	}
	if _, err := engTerm.StepOnce(ctx, "t1", ghostStepInst.ID); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown step, got %v", err)
	}
	// Lock contention in PollDue skips ErrNotAcquired cleanly.
	memLock := lock.NewMemory()
	engLock, _ := workflow.NewEngine(fs, workflow.WithUOWManager(mgr), workflow.WithLocker(memLock))
	_ = engLock.Register(workflow.NewDefinition("w_lock").Step("s", func(context.Context, *workflow.StepContext) error { return nil }))
	il, _ := engLock.Start(ctx, "w_lock", nil)
	held, err := memLock.Acquire(ctx, "wf:inst:"+il.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engLock.StepOnce(ctx, "t1", il.ID); !errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("expected ErrNotAcquired, got %v", err)
	}
	if adv, err := engLock.PollDue(ctx, 10); err != nil || adv != 0 {
		t.Fatalf("PollDue under held lock: adv=%d err=%v", adv, err)
	}
	_ = held.Release(ctx)

	// PollDue propagates ListDueInstances error.
	fs.listDueErr = fmt.Errorf("due query failed")
	if _, err := engLock.PollDue(ctx, 10); !errors.Is(err, fs.listDueErr) {
		t.Fatalf("expected listDueErr, got %v", err)
	}
	fs.listDueErr = nil

	// Exercise remaining error propagation & StepBack compensated-step cleanup paths.
	if err := (&workflow.StepContext{}).SetData(make(chan int)); err == nil {
		t.Fatal("expected SetData marshal error")
	}
	if err := engLock.Register(workflow.NewDefinition("")); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	fs.findSubsErr = errors.New("find subs failed")
	if _, err := engLock.PublishEvent(ctx, "e", "k", nil); !errors.Is(err, fs.findSubsErr) {
		t.Fatalf("expected findSubsErr, got %v", err)
	}
	fs.findSubsErr = nil

	// StepBack on failed instance with compensated step removes step from CompensatedSteps and propagates store errors.
	_ = engLock.Register(workflow.NewDefinition("w_sb_comp").
		Step("a", func(context.Context, *workflow.StepContext) error { return nil }).
		Compensate("a", func(context.Context, *workflow.StepContext) error { return nil }).
		Step("b", func(context.Context, *workflow.StepContext) error { return errors.New("b err") }))
	engSb, _ := workflow.NewEngine(fs, workflow.WithUOWManager(mgr), workflow.WithRetryPolicy(0, 2*time.Hour))
	_ = engSb.Register(workflow.NewDefinition("w_sb_comp").
		Step("a", func(context.Context, *workflow.StepContext) error { return nil }).
		Compensate("a", func(context.Context, *workflow.StepContext) error { return nil }).
		Step("b", func(context.Context, *workflow.StepContext) error { return errors.New("b err") }))
	isb, _ := engSb.Start(ctx, "w_sb_comp", nil)
	_, _ = engSb.StepOnce(ctx, "t1", isb.ID)   // a succeeds
	isb, _ = engSb.StepOnce(ctx, "t1", isb.ID) // b fails -> compensated
	// Flip to StatusFailed to exercise StepBack clearing CompensatedSteps.
	isb.Status = workflow.StatusFailed
	isb.Version++
	_ = st.UpdateInstance(ctx, isb, isb.Version-1)
	fs.deleteSubsErr = errors.New("del sub err")
	if _, err := engSb.StepBack(ctx, isb.ID); !errors.Is(err, fs.deleteSubsErr) {
		t.Fatalf("expected deleteSubsErr on StepBack, got %v", err)
	}
	fs.deleteSubsErr = nil
	if _, err := engSb.StepBack(ctx, isb.ID); err != nil {
		t.Fatalf("StepBack after clearing fault: %v", err)
	}

	// Store failure propagation in handleStepFailure, StepOnce WaitForEvent, Resume, Get, List, Suspend, Terminate.
	fs.insertErrErr = errors.New("insert err failed")
	engRetryErr, _ := workflow.NewEngine(fs, workflow.WithUOWManager(mgr), workflow.WithRetryPolicy(1, 2*time.Hour))
	_ = engRetryErr.Register(workflow.NewDefinition("w_fail_err").
		Step("boom", func(context.Context, *workflow.StepContext) error { return errors.New("step boom") }))
	ife, _ := engRetryErr.Start(ctx, "w_fail_err", nil)
	if _, err := engRetryErr.StepOnce(ctx, "t1", ife.ID); !errors.Is(err, fs.insertErrErr) {
		t.Fatalf("expected insertErrErr propagated on retry, got %v", err)
	}
	engNoRetryErr, _ := workflow.NewEngine(fs, workflow.WithUOWManager(mgr), workflow.WithRetryPolicy(0, time.Second))
	_ = engNoRetryErr.Register(workflow.NewDefinition("w_fail_err").
		Step("boom", func(context.Context, *workflow.StepContext) error { return errors.New("step boom") }))
	if _, err := engNoRetryErr.StepOnce(ctx, "t1", ife.ID); !errors.Is(err, fs.insertErrErr) {
		t.Fatalf("expected insertErrErr propagated on terminal failure, got %v", err)
	}
	fs.insertErrErr = nil
	// Verify backoff >= 1h cap branch on retry attempt 1.
	if ret, err := engRetryErr.StepOnce(ctx, "t1", ife.ID); err == nil || ret.NextWakeAt == nil {
		t.Fatalf("expected retry with capped 1h backoff, got %+v %v", ret, err)
	}

	// WaitForEvent ConsumeUnconsumedEvent and UpsertSubscription error propagation.
	_ = engNoRetryErr.Register(workflow.NewDefinition("w_ev_err").
		WaitForEvent("w", "ev.err", func(*workflow.StepContext) string { return "k-e" }))
	ieve, _ := engNoRetryErr.Start(ctx, "w_ev_err", nil)
	fs.consumeErr = errors.New("consume failed")
	if _, err := engNoRetryErr.StepOnce(ctx, "t1", ieve.ID); !errors.Is(err, fs.consumeErr) {
		t.Fatalf("expected consumeErr, got %v", err)
	}
	fs.consumeErr = nil
	ieve2, _ := engNoRetryErr.Start(ctx, "w_ev_err", nil)
	fs.upsertSubErr = errors.New("upsert sub failed")
	if _, err := engNoRetryErr.StepOnce(ctx, "t1", ieve2.ID); !errors.Is(err, fs.upsertSubErr) {
		t.Fatalf("expected upsertSubErr, got %v", err)
	}
	fs.upsertSubErr = nil

	// Resume ConsumeUnconsumedEvent error propagation + GetInstance error propagation.
	ieve3, _ := engNoRetryErr.Start(ctx, "w_ev_err", nil)
	_, _ = engNoRetryErr.StepOnce(ctx, "t1", ieve3.ID)
	_ = engNoRetryErr.Suspend(ctx, ieve3.ID)
	fs.consumeErr = errors.New("resume consume err")
	if err := engNoRetryErr.Resume(ctx, ieve3.ID); !errors.Is(err, fs.consumeErr) {
		t.Fatalf("expected resume consumeErr, got %v", err)
	}
	fs.consumeErr = nil
	fs.getInstanceErr = errors.New("get err")
	if _, err := engNoRetryErr.Get(ctx, ieve3.ID); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected getInstanceErr on Get, got %v", err)
	}
	if err := engNoRetryErr.Suspend(ctx, ieve3.ID); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected getInstanceErr on Suspend, got %v", err)
	}
	if err := engNoRetryErr.Resume(ctx, ieve3.ID); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected getInstanceErr on Resume, got %v", err)
	}
	if err := engNoRetryErr.Terminate(ctx, ieve3.ID, "x"); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected getInstanceErr on Terminate, got %v", err)
	}
	if _, err := engNoRetryErr.StepBack(ctx, ieve3.ID); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected getInstanceErr on StepBack, got %v", err)
	}
	if _, err := engNoRetryErr.StepOnce(ctx, "t1", ieve3.ID); !errors.Is(err, fs.getInstanceErr) {
		t.Fatalf("expected getInstanceErr on StepOnce, got %v", err)
	}
	fs.getInstanceErr = nil
}
