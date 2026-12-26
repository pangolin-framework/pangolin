package workflow_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestDynamicDefinitionCompileRejectsBadGraphsAndCycles(t *testing.T) {
	reg := workflow.NewActivityRegistry()
	if err := reg.Register("notify", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
		t.Fatal(err)
	}

	// Valid graph with WaitForEvent timeout.
	_, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name:      "po_approval",
		Version:   1,
		FirstStep: "wait",
		Steps: []workflow.StepSpec{
			{Name: "wait", Kind: "wait_event", EventName: "approved", TimeoutSeconds: 300, OnTimeoutStep: "escalate", NextStep: "done"},
			{Name: "escalate", Kind: "task", Activity: "notify"},
			{Name: "done", Kind: "task", Activity: "notify"},
		},
	}, reg)
	if err != nil {
		t.Fatalf("valid DefinitionSpec failed: %v", err)
	}

	// Unregistered activity rejected.
	if _, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name:      "bad_act",
		Version:   1,
		FirstStep: "s1",
		Steps:     []workflow.StepSpec{{Name: "s1", Kind: "task", Activity: "evil_script"}},
	}, reg); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("unregistered activity = %v, want ErrInvalid", err)
	}

	// Unreachable orphan step rejected.
	if _, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name:      "orphan",
		Version:   1,
		FirstStep: "s1",
		Steps: []workflow.StepSpec{
			{Name: "s1", Kind: "task", Activity: "notify"},
			{Name: "s2", Kind: "task", Activity: "notify"},
		},
	}, reg); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("orphan step = %v, want ErrInvalid", err)
	}

	// Synchronous cycle with no Wait* step rejected.
	if _, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name:      "cycle",
		Version:   1,
		FirstStep: "s1",
		Steps: []workflow.StepSpec{
			{Name: "s1", Kind: "task", Activity: "notify", NextStep: "s2"},
			{Name: "s2", Kind: "task", Activity: "notify", NextStep: "s1"},
		},
	}, reg); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("sync cycle = %v, want ErrInvalid", err)
	}
}

func TestWaitForEventWithTimeoutSLATransition(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	store, mgr, cleanup := openWF(t)
	defer cleanup()
	eng, err := workflow.NewEngine(store, workflow.WithClock(clk), workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	escalated := false
	def := workflow.NewDefinition("sla_demo").
		WaitForEventWithTimeout("await_approval", "po.approved", func(sc *workflow.StepContext) string { return sc.InstanceID }, 10*time.Minute, "escalate").
		Step("finish", func(context.Context, *workflow.StepContext) error { return nil }).
		Next("finish", "").
		Step("escalate", func(context.Context, *workflow.StepContext) error { escalated = true; return nil })
	def.Next("await_approval", "finish")
	if err := eng.Register(def); err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})

	// Dynamic compiled v3 preserves DefinitionVersion and coexists with v1.
	actReg := workflow.NewActivityRegistry()
	if err := actReg.Register("v1_act", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := actReg.Register("v3_act", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
		t.Fatal(err)
	}
	dynV1, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name: "dyn_ver", Version: 1, FirstStep: "s1",
		Steps: []workflow.StepSpec{{Name: "s1", Kind: "task", Activity: "v1_act"}},
	}, actReg)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Register(dynV1); err != nil {
		t.Fatal(err)
	}
	instV1, err := eng.Start(aCtx, "dyn_ver", nil)
	if err != nil || instV1.DefinitionVersion != 1 {
		t.Fatalf("v1 start = (%+v, %v), want version 1", instV1, err)
	}
	dynV3, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name: "dyn_ver", Version: 3, FirstStep: "s3",
		Steps: []workflow.StepSpec{{Name: "s3", Kind: "task", Activity: "v3_act"}},
	}, actReg)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Register(dynV3); err != nil {
		t.Fatal(err)
	}
	instV3, err := eng.Start(aCtx, "dyn_ver", nil)
	if err != nil || instV3.DefinitionVersion != 3 || instV3.CurrentStep != "s3" {
		t.Fatalf("v3 start = (%+v, %v), want version 3 step s3", instV3, err)
	}
	// Existing v1 instance continues executing v1 step s1.
	if steppedV1, err := eng.StepOnce(aCtx, "t-1", instV1.ID); err != nil || steppedV1.Status != workflow.StatusCompleted {
		t.Fatalf("v1 StepOnce = (%+v, %v)", steppedV1, err)
	}
	// Negative version rejected.
	if _, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name: "bad_ver", Version: -1, FirstStep: "s1",
		Steps: []workflow.StepSpec{{Name: "s1", Kind: "task", Activity: "v1_act"}},
	}, actReg); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("negative version expected ErrInvalid, got %v", err)
	}

	inst, err := eng.Start(aCtx, "sla_demo", map[string]string{"po": "1"})
	if err != nil {
		t.Fatal(err)
	}
	// Enter WaitForEventWithTimeout -> StatusWaiting with NextWakeAt set.
	inst, err = eng.StepOnce(aCtx, "t-1", inst.ID)
	if err != nil || inst.Status != workflow.StatusWaiting || inst.NextWakeAt == nil {
		t.Fatalf("after entering wait = (%+v, %v)", inst, err)
	}
	// Suspend & Resume must preserve SLA deadline (NextWakeAt).
	origDeadline := *inst.NextWakeAt
	if err := eng.Suspend(aCtx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := eng.Resume(aCtx, inst.ID); err != nil {
		t.Fatal(err)
	}
	resumed, err := eng.Get(aCtx, inst.ID)
	if err != nil || resumed.Status != workflow.StatusWaiting || resumed.NextWakeAt == nil || !resumed.NextWakeAt.Equal(origDeadline) {
		t.Fatalf("Resume lost SLA deadline: got %+v want %v err=%v", resumed, origDeadline, err)
	}
	// Advance clock past SLA deadline -> transitions to escalate!
	clk.Advance(11 * time.Minute)
	inst, err = eng.StepOnce(aCtx, "t-1", inst.ID)
	if err != nil || inst.CurrentStep != "escalate" || inst.Status != workflow.StatusRunning {
		t.Fatalf("after SLA timeout = (%+v, %v)", inst, err)
	}
	inst, err = eng.StepOnce(aCtx, "t-1", inst.ID)
	if err != nil || inst.Status != workflow.StatusCompleted || !escalated {
		t.Fatalf("after escalate = (%+v, escalated=%v, err=%v)", inst, escalated, err)
	}
}

func TestWorkflowRestartDoesNotFallbackV0ToLatest(t *testing.T) {
	store, mgr, cleanup := openWF(t)
	defer cleanup()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	if err != nil {
		t.Fatal(err)
	}
	oldEng, err := workflow.NewEngine(store, workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	if err := oldEng.Register(workflow.NewDefinition("flow").Step("do", func(context.Context, *workflow.StepContext) error { return nil })); err != nil {
		t.Fatal(err)
	}
	inst, err := oldEng.Start(ctx, "flow", nil)
	if err != nil || inst.DefinitionVersion != 0 {
		t.Fatalf("Start = (%+v, %v)", inst, err)
	}
	newEng, err := workflow.NewEngine(store, workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	defV3 := workflow.NewDefinition("flow").Step("do", func(context.Context, *workflow.StepContext) error { ran = true; return nil })
	defV3.Version = 3
	if err := newEng.Register(defV3); err != nil {
		t.Fatal(err)
	}
	res, err := newEng.StepOnce(ctx, "t-1", inst.ID)
	if ran || !errors.Is(err, workflow.ErrNotFound) {
		t.Fatalf("v0 instance after restart = (%+v, ran=%v, err=%v), want ErrNotFound without running v3", res, ran, err)
	}
}
