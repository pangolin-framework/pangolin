package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type fakeOutbox struct{ published []any }

func (f *fakeOutbox) Publish(_ context.Context, ev any) error {
	f.published = append(f.published, ev)
	return nil
}

func openWF(t *testing.T) (*wfdb.Store, uow.UnitOfWorkManager, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wf.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wf": wfdb.MigrationsFor(d.Engine)}), 4800011, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wf", Directory: "wf"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	st, _ := wfdb.NewStore(res.Pool(), d)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	return st, mgr, func() { _ = res.Pool().Close() }
}

func TestDefinitionValidationAndErrorMeta(t *testing.T) {
	if workflow.ErrConflict.Code() != "WORKFLOW_CONFLICT" || workflow.ErrConflict.HTTPStatus() != 409 {
		t.Fatal("err meta")
	}
	if _, err := workflow.NewEngine(nil); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	for _, d := range []*workflow.Definition{
		nil,
		workflow.NewDefinition(""),
		workflow.NewDefinition("s1").Step("a", nil),
		workflow.NewDefinition("s2").Branch("b", nil),
		workflow.NewDefinition("s3").WaitForEvent("w", "", nil),
		workflow.NewDefinition("s4").WaitUntil("u", nil),
		workflow.NewDefinition("s5").Step("a", func(context.Context, *workflow.StepContext) error { return nil }).Next("a", "missing"),
	} {
		if err := d.Validate(); !errors.Is(err, workflow.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %+v, got %v", d, err)
		}
	}
}

func TestWorkflowFullLifecycleWaitEventTimerBranchStepBackAndCompensation(t *testing.T) {
	st, mgr, cleanup := openWF(t)
	defer cleanup()

	baseNow := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	curNow := baseNow
	tenantActive := true
	ob := &fakeOutbox{}

	eng, err := workflow.NewEngine(st,
		workflow.WithUOWManager(mgr),
		workflow.WithLocker(lock.NewMemory()),
		workflow.WithOutbox(ob),
		workflow.WithClock(clock.Func(func() time.Time { return curNow })),
		workflow.WithRetryPolicy(1, 2*time.Second),
		workflow.WithTenantActiveChecker(func(_ context.Context, _ string) (bool, error) { return tenantActive, nil }),
		workflow.WithScopeBinder(func(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
			resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
				return scope.PrincipalRef{Kind: "service", ID: "wf-worker"}, ref.TenantID, true
			})
			return resolver.Bind(ctx, ref)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	type approvalData struct {
		Amount   int    `json:"amount"`
		Approved bool   `json:"approved"`
		Stage    string `json:"stage"`
	}

	// Workflow 1: Step -> WaitForEvent -> WaitUntil -> Branch -> Finalize.
	wfApproval := workflow.NewDefinition("approval").
		Step("prepare", func(ctx context.Context, sc *workflow.StepContext) error {
			var d approvalData
			_ = sc.DecodeData(&d)
			d.Stage = "prepared"
			if err := sc.Publish(ctx, map[string]string{"event": "prepared"}); err != nil {
				return err
			}
			return sc.SetData(d)
		}).
		WaitForEvent("wait_mgr", "mgr.approved", func(sc *workflow.StepContext) string { return sc.InstanceID }).
		WaitUntil("cool_down", func(_ *workflow.StepContext) time.Duration { return 10 * time.Minute }).
		Branch("route", func(_ context.Context, sc *workflow.StepContext) (string, error) {
			var d approvalData
			_ = sc.DecodeData(&d)
			if d.Amount >= 100 {
				return "finalize", nil
			}
			return "", nil
		}).
		Step("finalize", func(_ context.Context, sc *workflow.StepContext) error {
			var d approvalData
			_ = sc.DecodeData(&d)
			d.Stage = "finalized"
			return sc.SetData(d)
		})

	if err := eng.Register(wfApproval); err != nil {
		t.Fatal(err)
	}
	if err := eng.Register(wfApproval); !errors.Is(err, workflow.ErrConflict) {
		t.Fatal("expected duplicate workflow error")
	}

	ctxT1 := scopedCtx(t, "t1")
	ctxT2 := scopedCtx(t, "t2")
	inst, err := eng.Start(ctxT1, "approval", approvalData{Amount: 500})
	if err != nil || inst.Status != workflow.StatusRunning || inst.StateFormat != workflow.StateFormatV1 {
		t.Fatalf("Start: %+v %v", inst, err)
	}

	// Suspended tenant defers execution without running business step!
	tenantActive = false
	deferred, err := eng.StepOnce(ctxT1, "t1", inst.ID)
	if err != nil || deferred.CurrentStep != "prepare" || !deferred.NextWakeAt.After(baseNow) {
		t.Fatalf("expected deferred on inactive tenant, got %+v %v", deferred, err)
	}
	tenantActive = true

	// Step 1: prepare -> advances to wait_mgr and publishes outbox event.
	inst, err = eng.StepOnce(ctxT1, "t1", inst.ID)
	if err != nil || inst.CurrentStep != "wait_mgr" || len(ob.published) != 1 {
		t.Fatalf("after prepare: %+v %v", inst, err)
	}

	// StepBack rewinds back to "prepare" with original data!
	inst, err = eng.StepBack(ctxT1, inst.ID)
	if err != nil || inst.CurrentStep != "prepare" || inst.Status != workflow.StatusRunning {
		t.Fatalf("StepBack: %+v %v", inst, err)
	}
	// StepBack when no checkpoints left returns ErrNoCheckpoint.
	if _, err := eng.StepBack(ctxT1, inst.ID); !errors.Is(err, workflow.ErrNoCheckpoint) {
		t.Fatalf("expected ErrNoCheckpoint, got %v", err)
	}

	// Re-run prepare -> wait_mgr -> pauses in StatusWaiting!
	inst, err = eng.StepOnce(ctxT1, "t1", inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	inst, err = eng.StepOnce(ctxT1, "t1", inst.ID)
	if err != nil || inst.Status != workflow.StatusWaiting || inst.WaitEventName != "mgr.approved" {
		t.Fatalf("expected waiting for event, got %+v %v", inst, err)
	}

	// Tenant t2 publishing matching event key must NOT wake tenant t1's instance!
	wokenT2, err := eng.PublishEvent(ctxT2, "mgr.approved", inst.ID, map[string]bool{"ok": true})
	if err != nil || wokenT2 != 0 {
		t.Fatalf("cross-tenant event wake! woken=%d err=%v", wokenT2, err)
	}

	// Tenant t1 publishes event -> wakes instance!
	wokenT1, err := eng.PublishEvent(ctxT1, "mgr.approved", inst.ID, map[string]bool{"ok": true})
	if err != nil || wokenT1 != 1 {
		t.Fatalf("expected 1 woken, got %d %v", wokenT1, err)
	}
	// Advance wait_mgr -> cool_down -> pauses in StatusWaiting for 10m timer!
	inst, err = eng.StepOnce(ctxT1, "t1", inst.ID)
	if err != nil || inst.CurrentStep != "cool_down" {
		t.Fatalf("after event resume: %+v %v", inst, err)
	}
	inst, err = eng.StepOnce(ctxT1, "t1", inst.ID)
	if err != nil || inst.Status != workflow.StatusWaiting || inst.NextWakeAt == nil {
		t.Fatalf("expected waiting timer: %+v %v", inst, err)
	}
	// Stepping before timer elapses is a no-op.
	if same, err := eng.StepOnce(ctxT1, "t1", inst.ID); err != nil || same.Status != workflow.StatusWaiting {
		t.Fatalf("premature timer step: %+v %v", same, err)
	}

	// Advance clock past 10m and use PollDue (with background context exercising ScopeBinder!).
	curNow = curNow.Add(15 * time.Minute)
	n, err := eng.PollDue(context.Background(), 10)
	if err != nil || n != 1 {
		t.Fatalf("PollDue timer: n=%d err=%v", n, err)
	}
	// Route -> Finalize -> Completed!
	if _, err := eng.PollDue(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.PollDue(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	done, err := eng.Get(ctxT1, inst.ID)
	if err != nil || done.Status != workflow.StatusCompleted {
		t.Fatalf("expected Completed, got %+v %v", done, err)
	}

	// Suspend / Resume / Terminate + List.
	inst2, _ := eng.Start(ctxT1, "approval", approvalData{Amount: 50})
	if err := eng.Suspend(ctxT1, inst2.ID); err != nil {
		t.Fatal(err)
	}
	if err := eng.Suspend(ctxT1, inst2.ID); !errors.Is(err, workflow.ErrStateTransition) {
		t.Fatalf("expected ErrStateTransition on double suspend, got %v", err)
	}
	if err := eng.Resume(ctxT1, inst2.ID); err != nil {
		t.Fatal(err)
	}
	if err := eng.Terminate(ctxT1, inst2.ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StepBack(ctxT1, inst2.ID); !errors.Is(err, workflow.ErrStateTransition) {
		t.Fatal(err)
	}
	all, err := eng.List(ctxT1, workflow.ListFilter{WorkflowName: "approval", Status: workflow.StatusCompleted})
	if err != nil || len(all) != 1 {
		t.Fatalf("List: %+v %v", all, err)
	}

	// Workflow 2: Retry backoff -> retries exhausted -> reverse Compensate chain!
	var compOrder []string
	wfComp := workflow.NewDefinition("saga_local").
		Step("reserve", func(_ context.Context, _ *workflow.StepContext) error { return nil }).
		Compensate("reserve", func(_ context.Context, _ *workflow.StepContext) error {
			compOrder = append(compOrder, "undo_reserve")
			return nil
		}).
		Step("charge", func(_ context.Context, _ *workflow.StepContext) error { return errors.New("card declined") })
	if err := eng.Register(wfComp); err != nil {
		t.Fatal(err)
	}
	ic, err := eng.Start(ctxT1, "saga_local", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = eng.StepOnce(ctxT1, "t1", ic.ID) // reserve succeeds
	// Attempt 1 fails -> schedules retry (maxRetries=1).
	ic, err = eng.StepOnce(ctxT1, "t1", ic.ID)
	if err == nil || ic.RetryCount != 1 || ic.Status != workflow.StatusRunning {
		t.Fatalf("expected retry 1, got %+v %v", ic, err)
	}
	// Attempt 2 fails -> retries exhausted -> compensates reserve -> StatusCompensated!
	ic, err = eng.StepOnce(ctxT1, "t1", ic.ID)
	if err == nil || ic.Status != workflow.StatusCompensated || len(compOrder) != 1 {
		t.Fatalf("expected StatusCompensated, got %+v %v comp=%v", ic, err, compOrder)
	}
	errsList, err := st.ListErrors(ctxT1, "t1", ic.ID)
	if err != nil || len(errsList) != 2 {
		t.Fatalf("expected 2 error records, got %+v %v", errsList, err)
	}

	// Pre-published event consumed immediately on WaitForEvent!
	wfPre := workflow.NewDefinition("pre_ev").
		WaitForEvent("w", "ready", func(*workflow.StepContext) string { return "k1" })
	_ = eng.Register(wfPre)
	if _, err := eng.PublishEvent(ctxT1, "ready", "k1", map[string]string{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	ip, _ := eng.Start(ctxT1, "pre_ev", nil)
	ip, err = eng.StepOnce(ctxT1, "t1", ip.ID)
	if err != nil || ip.Status != workflow.StatusCompleted {
		t.Fatalf("expected pre-published event to complete workflow, got %+v %v", ip, err)
	}
	var rawState map[string]any
	_ = json.Unmarshal([]byte(ip.StateJSON), &rawState)

	// Uncompensated failure -> StatusFailed; zero-delay WaitUntil; bad branch target; StepOnce edge cases; unscoped errors.
	wfFail := workflow.NewDefinition("fail_no_comp").
		WaitUntil("zero_wait", func(*workflow.StepContext) time.Duration { return 0 }).
		Step("boom", func(ctx context.Context, sc *workflow.StepContext) error {
			_ = (&workflow.StepContext{}).Publish(ctx, "x") // nil outbox error
			return errors.New("fatal")
		})
	_ = eng.Register(wfFail)
	engNoRetry, _ := workflow.NewEngine(st, workflow.WithRetryPolicy(0, time.Second))
	_ = engNoRetry.Register(wfFail)
	ifail, _ := engNoRetry.Start(ctxT1, "fail_no_comp", nil)
	ifail, _ = engNoRetry.StepOnce(ctxT1, "t1", ifail.ID) // zero_wait completes immediately
	ifail, _ = engNoRetry.StepOnce(ctxT1, "t1", ifail.ID) // boom fails -> StatusFailed
	if ifail.Status != workflow.StatusFailed {
		t.Fatalf("expected StatusFailed, got %+v", ifail)
	}
	// Stepping terminal instance is a no-op.
	if same, err := engNoRetry.StepOnce(ctxT1, "t1", ifail.ID); err != nil || same.Status != workflow.StatusFailed {
		t.Fatal(err)
	}
	// Waiting-on-event StepOnce is a no-op; missing instance returns ErrNotFound.
	wfWait := workflow.NewDefinition("wait_only").WaitForEvent("w", "e", func(*workflow.StepContext) string { return "k" })
	_ = engNoRetry.Register(wfWait)
	iw, _ := engNoRetry.Start(ctxT1, "wait_only", nil)
	_, _ = engNoRetry.StepOnce(ctxT1, "t1", iw.ID)
	if same, err := engNoRetry.StepOnce(ctxT1, "t1", iw.ID); err != nil || same.Status != workflow.StatusWaiting {
		t.Fatal(err)
	}
	if _, err := engNoRetry.StepOnce(ctxT1, "t1", "missing"); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := engNoRetry.StepOnce(nil, "", ""); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	// Bad branch target returns ErrInvalid.
	wfBadBr := workflow.NewDefinition("bad_br").Branch("b", func(context.Context, *workflow.StepContext) (string, error) { return "ghost", nil })
	_ = engNoRetry.Register(wfBadBr)
	ibb, _ := engNoRetry.Start(ctxT1, "bad_br", nil)
	if _, err := engNoRetry.StepOnce(ctxT1, "t1", ibb.ID); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	// Unscoped & invalid arg errors.
	if _, err := eng.Start(nil, "a", nil); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.Start(context.Background(), "a", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := eng.Start(ctxT1, "missing", nil); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := eng.PublishEvent(nil, "", "", nil); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.PublishEvent(context.Background(), "e", "k", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := eng.Suspend(nil, ""); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if err := eng.Suspend(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := eng.Suspend(ctxT1, "missing"); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := eng.StepBack(nil, ""); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.StepBack(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := eng.StepBack(ctxT1, "missing"); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := eng.Get(nil, ""); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.Get(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := eng.Get(ctxT1, "missing"); !errors.Is(err, workflow.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := eng.List(nil, workflow.ListFilter{}); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.List(context.Background(), workflow.ListFilter{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	_, _ = engNoRetry.PollDue(ctxT1, 0)
	if _, err := eng.Start(ctxT1, "approval", make(chan int)); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.PublishEvent(ctxT1, "e", "k", make(chan int)); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if err := (&workflow.StepContext{}).DecodeData(&struct{}{}); err != nil {
		t.Fatal(err)
	}
	wfBrErr := workflow.NewDefinition("br_err").Branch("b", func(context.Context, *workflow.StepContext) (string, error) { return "", errors.New("br-boom") })
	_ = engNoRetry.Register(wfBrErr)
	ibe, _ := engNoRetry.Start(ctxT1, "br_err", nil)
	_, _ = engNoRetry.StepOnce(ctxT1, "t1", ibe.ID)
}
