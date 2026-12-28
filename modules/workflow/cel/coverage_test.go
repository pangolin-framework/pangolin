package cel_test

import (
	"context"
	"encoding/json"
	"testing"

	decCEL "github.com/pangolin-framework/pangolin/modules/decisions/cel"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfcel "github.com/pangolin-framework/pangolin/modules/workflow/cel"
)

func TestWorkflowCELBridgeErrorPaths(t *testing.T) {
	ctx := context.Background()
	ev := wfcel.NewEvaluator(nil, decCEL.DefaultCostLimits())
	if _, err := ev.CompileCondition("1 +"); err == nil {
		t.Fatal("expected syntax error")
	}
	if _, err := ev.CompileCondition(`"not_a_bool"`); err == nil {
		t.Fatal("expected non-bool type error")
	}
	pred, err := ev.CompileCondition("amount > 10")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pred(ctx, &workflow.StepContext{Data: json.RawMessage(`{invalid`)}); err == nil {
		t.Fatal("expected invalid JSON data error")
	}
	ok, err := pred(ctx, &workflow.StepContext{Data: json.RawMessage(`{"amount": 25}`)})
	if err != nil || !ok {
		t.Fatalf("got (%v, %v), want true", ok, err)
	}
	ok2, err := pred(ctx, &workflow.StepContext{Data: json.RawMessage(`{"amount": 5}`)})
	if err != nil || ok2 {
		t.Fatalf("got (%v, %v), want false", ok2, err)
	}
	if _, err := pred(ctx, nil); err == nil {
		t.Fatal("expected missing field eval error on nil StepContext")
	}
}
