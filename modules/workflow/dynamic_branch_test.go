package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubCondEval struct{}

func (stubCondEval) CompileCondition(expr string) (func(context.Context, *workflow.StepContext) (bool, error), error) {
	if expr == "bad" {
		return nil, errors.New("syntax error")
	}
	return func(_ context.Context, sc *workflow.StepContext) (bool, error) {
		var m map[string]any
		if err := json.Unmarshal(sc.Data, &m); err != nil {
			return false, err
		}
		return m["route"] == expr, nil
	}, nil
}

func TestDynamicDefinitionBranchAndCycleChecks(t *testing.T) {
	reg := workflow.NewActivityRegistry()
	var chosen string
	_ = reg.Register("fast", func(context.Context, *workflow.StepContext) error { chosen = "fast"; return nil })
	_ = reg.Register("manual", func(context.Context, *workflow.StepContext) error { chosen = "manual"; return nil })

	// Branch without ConditionEvaluator fails.
	spec := workflow.ConditionalDefinitionSpec{
		Name: "br_flow", Version: 1, FirstStep: "decide",
		Steps: []workflow.ConditionalStepSpec{
			{StepSpec: workflow.StepSpec{Name: "decide", Kind: "branch"}, Cases: []workflow.BranchCase{{Condition: "fast", NextStep: "go_fast"}}, DefaultNextStep: "go_manual"},
			{StepSpec: workflow.StepSpec{Name: "go_fast", Kind: "task", Activity: "fast"}},
			{StepSpec: workflow.StepSpec{Name: "go_manual", Kind: "task", Activity: "manual"}},
		},
	}
	if _, err := workflow.CompileDefinitionSpecWithConditions(spec, reg, nil); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("missing evaluator = %v, want ErrInvalid", err)
	}

	for _, bad := range []workflow.ConditionalStepSpec{
		{StepSpec: workflow.StepSpec{Name: "decide", Kind: "task", Activity: "fast"}, DefaultNextStep: "go_manual"},
		{StepSpec: workflow.StepSpec{Name: "decide", Kind: "branch", NextStep: "go_manual"}, Cases: spec.Steps[0].Cases},
	} {
		invalid := spec
		invalid.Steps = append([]workflow.ConditionalStepSpec{bad}, spec.Steps[1:]...)
		if _, err := workflow.CompileDefinitionSpecWithConditions(invalid, reg, stubCondEval{}); !errors.Is(err, workflow.ErrInvalid) {
			t.Fatal("ignored routing", err)
		}
	}
	// Valid branch compiles and executes.
	def, err := workflow.CompileDefinitionSpecWithConditions(spec, reg, stubCondEval{})
	if err != nil {
		t.Fatalf("CompileDefinitionSpecWithConditions: %v", err)
	}
	store, mgr, cleanup := openWF(t)
	defer cleanup()
	eng, err := workflow.NewEngine(store, workflow.WithUOWManager(mgr))
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Register(def); err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(t.Context(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})

	inst, err := eng.Start(aCtx, "br_flow", map[string]string{"route": "fast"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err = eng.StepOnce(aCtx, "t-1", inst.ID)
	if err != nil || inst.CurrentStep != "go_fast" {
		t.Fatalf("branch step = (%+v, %v), want go_fast", inst, err)
	}
	if _, err = eng.StepOnce(aCtx, "t-1", inst.ID); err != nil || chosen != "fast" {
		t.Fatalf("chosen = %q err = %v", chosen, err)
	}

	// Default branch route works.
	inst2, err := eng.Start(aCtx, "br_flow", map[string]string{"route": "other"})
	if err != nil {
		t.Fatal(err)
	}
	inst2, err = eng.StepOnce(aCtx, "t-1", inst2.ID)
	if err != nil || inst2.CurrentStep != "go_manual" {
		t.Fatalf("default branch = (%+v, %v), want go_manual", inst2, err)
	}

	// Synchronous cycle through branch is rejected.
	cycleSpec := workflow.ConditionalDefinitionSpec{
		Name: "br_cycle", Version: 1, FirstStep: "decide",
		Steps: []workflow.ConditionalStepSpec{
			{StepSpec: workflow.StepSpec{Name: "decide", Kind: "branch"}, Cases: []workflow.BranchCase{{Condition: "fast", NextStep: "loop"}}, DefaultNextStep: ""},
			{StepSpec: workflow.StepSpec{Name: "loop", Kind: "task", Activity: "fast", NextStep: "decide"}},
		},
	}
	if _, err := workflow.CompileDefinitionSpecWithConditions(cycleSpec, reg, stubCondEval{}); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("branch sync cycle = %v, want ErrInvalid", err)
	}

	// Invalid condition expression rejected at compile time.
	badSpec := workflow.ConditionalDefinitionSpec{
		Name: "br_bad", Version: 1, FirstStep: "decide",
		Steps: []workflow.ConditionalStepSpec{
			{StepSpec: workflow.StepSpec{Name: "decide", Kind: "branch"}, Cases: []workflow.BranchCase{{Condition: "bad", NextStep: ""}}},
		},
	}
	if _, err := workflow.CompileDefinitionSpecWithConditions(badSpec, reg, stubCondEval{}); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("bad cond = %v, want ErrInvalid", err)
	}
}
