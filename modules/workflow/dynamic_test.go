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

	inst, err := eng.Start(aCtx, "sla_demo", map[string]string{"po": "1"})
	if err != nil {
		t.Fatal(err)
	}
	// Enter WaitForEventWithTimeout -> StatusWaiting with NextWakeAt set.
	inst, err = eng.StepOnce(aCtx, "t-1", inst.ID)
	if err != nil || inst.Status != workflow.StatusWaiting || inst.NextWakeAt == nil {
		t.Fatalf("after entering wait = (%+v, %v)", inst, err)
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
