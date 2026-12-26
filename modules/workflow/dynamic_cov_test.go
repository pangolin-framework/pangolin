package workflow_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/workflow"
)

func TestDynamicWorkflowCoverageEdgeCases(t *testing.T) {
	reg := workflow.NewActivityRegistry()
	if err := reg.Register("", nil); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.Register("act", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register("act", func(context.Context, *workflow.StepContext) error { return nil }); !errors.Is(err, workflow.ErrConflict) {
		t.Fatal(err)
	}
	if err := reg.RegisterCompensate("", nil); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatal(err)
	}
	if err := reg.RegisterCompensate("undo", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := reg.RegisterCompensate("undo", func(context.Context, *workflow.StepContext) error { return nil }); !errors.Is(err, workflow.ErrConflict) {
		t.Fatal(err)
	}
	// Valid graph using task + compensate + wait_until + wait_event with EventKeyField.
	def, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
		Name: "full", Version: 1,
		Steps: []workflow.StepSpec{
			{Name: "s1", Kind: "task", Activity: "act", Compensate: "undo", NextStep: "delay"},
			{Name: "delay", Kind: "wait_until", DelaySeconds: 10, NextStep: "ev"},
			{Name: "ev", Kind: "wait_event", EventName: "go", EventKeyField: "id"},
		},
	}, reg)
	if err != nil || def == nil {
		t.Fatalf("CompileDefinitionSpec valid full = (%v, %v)", def, err)
	}
	// Reject bad graphs.
	cases := []workflow.DefinitionSpec{
		{},
		{Name: "x", Steps: []workflow.StepSpec{{Name: "", Kind: "task"}}},
		{Name: "x", Steps: []workflow.StepSpec{{Name: "a", Kind: "task", Activity: "act"}, {Name: "a", Kind: "task", Activity: "act"}}},
		{Name: "x", FirstStep: "missing", Steps: []workflow.StepSpec{{Name: "a", Kind: "task", Activity: "act"}}},
		{Name: "x", FirstStep: "a", Steps: []workflow.StepSpec{{Name: "a", Kind: "task", Activity: "act", NextStep: "missing"}}},
		{Name: "x", FirstStep: "a", Steps: []workflow.StepSpec{{Name: "a", Kind: "wait_event", EventName: "e", OnTimeoutStep: "missing"}}},
		{Name: "x", FirstStep: "a", Steps: []workflow.StepSpec{{Name: "a", Kind: "task", Activity: "act", Compensate: "missing"}}},
		{Name: "x", FirstStep: "a", Steps: []workflow.StepSpec{{Name: "a", Kind: "wait_event"}}},
		{Name: "x", FirstStep: "a", Steps: []workflow.StepSpec{{Name: "a", Kind: "wait_until", DelaySeconds: 0}}},
		{Name: "x", FirstStep: "a", Steps: []workflow.StepSpec{{Name: "a", Kind: "bogus"}}},
	}
	for i, spec := range cases {
		if _, err := workflow.CompileDefinitionSpec(spec, reg); !errors.Is(err, workflow.ErrInvalid) {
			t.Fatalf("case %d: got %v, want ErrInvalid", i, err)
		}
	}
}
