package cel_test

import (
	"context"
	"errors"
	"testing"

	decCEL "github.com/pangolin-framework/pangolin/modules/decisions/cel"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfcel "github.com/pangolin-framework/pangolin/modules/workflow/cel"
)

func TestWorkflowCELBridgeCompileAndRoute(t *testing.T) {
	reg := workflow.NewActivityRegistry()
	_ = reg.Register("auto", func(context.Context, *workflow.StepContext) error { return nil })
	_ = reg.Register("review", func(context.Context, *workflow.StepContext) error { return nil })
	eval := wfcel.NewEvaluator(nil, decCEL.DefaultCostLimits())

	def, err := workflow.CompileDefinitionSpecWithConditions(workflow.ConditionalDefinitionSpec{
		Name: "order_route", Version: 1, FirstStep: "route",
		Steps: []workflow.ConditionalStepSpec{
			{
				StepSpec:        workflow.StepSpec{Name: "route", Kind: "branch"},
				Cases:           []workflow.BranchCase{{Condition: `amount >= 1000 && vip == true`, NextStep: "go_review"}},
				DefaultNextStep: "go_auto",
			},
			{StepSpec: workflow.StepSpec{Name: "go_review", Kind: "task", Activity: "review"}},
			{StepSpec: workflow.StepSpec{Name: "go_auto", Kind: "task", Activity: "auto"}},
		},
	}, reg, eval)
	if err != nil {
		t.Fatalf("CompileDefinitionSpecWithConditions: %v", err)
	}
	if def == nil {
		t.Fatal("nil definition")
	}

	pred, err := eval.CompileCondition(`amount >= 1000`)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := pred(context.Background(), &workflow.StepContext{Data: []byte(`{"amount": 1500}`)})
	if err != nil || !ok {
		t.Fatalf("pred = (%v, %v), want true", ok, err)
	}
	if _, err := eval.CompileCondition(`"not-a-bool"`); !errors.Is(err, decCEL.ErrCompile) {
		t.Fatalf("non-bool condition err = %v, want ErrCompile", err)
	}
}
