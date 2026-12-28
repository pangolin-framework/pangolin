package stateful_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
)

func TestStatefulValidationAndEngineCoverage(t *testing.T) {
	// RuleSpec validation errors.
	for _, bad := range []stateful.RuleSpec{
		{},
		{ID: "r1"},
		{ID: "r1", DecisionName: "x", For: -time.Second},
		{ID: "r1", DecisionName: "x", AbsentFor: -time.Second},
		{ID: "r1", DecisionName: "x", ClearFor: -time.Second},
		{ID: "r1", DecisionName: "x", Window: time.Minute, MinOccurrences: 0},
		{ID: "r1", DecisionName: "x", GroupBy: "g", MinSubjects: 0},
		{ID: "r1", DecisionName: "x", TimeMode: "bogus"},
		{ID: "r1", DecisionName: "x", WindowKind: "bogus"},
		{ID: "r1", DecisionName: "x", Mode: "bogus"},
		{ID: "r1", DecisionName: "x", WatermarkLag: -time.Second},
	} {
		if err := bad.Validate(); !errors.Is(err, stateful.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %+v, got %v", bad, err)
		}
	}
	if _, err := stateful.NewEngine(stateful.Config{}); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid on nil store")
	}
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	spec, _ := decisions.Define[struct {
		Hot   bool `json:"hot"`
		Clear bool `json:"clear"`
	}, bool]("stf.cov")
	spec = spec.WithFallback(func(_ context.Context, in struct {
		Hot   bool `json:"hot"`
		Clear bool `json:"clear"`
	}) (bool, *float64, error) {
		return in.Hot, nil, nil
	})
	clrSpec, _ := decisions.Define[struct {
		Hot   bool `json:"hot"`
		Clear bool `json:"clear"`
	}, bool]("stf.clr")
	clrSpec = clrSpec.WithFallback(func(_ context.Context, in struct {
		Hot   bool `json:"hot"`
		Clear bool `json:"clear"`
	}) (bool, *float64, error) {
		return in.Clear, nil, nil
	})
	_ = decisions.RegisterSpec(decSvc, spec)
	_ = decisions.RegisterSpec(decSvc, clrSpec)

	ms := stateful.NewMemoryStore()
	eng, err := stateful.NewEngine(stateful.Config{Store: ms, Decisions: decSvc, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	// LocalHandler returns matching event type.
	h := eng.LocalHandler()
	if h.Handle == nil {
		t.Fatal("nil LocalHandler.Handle")
	}
	// Duplicate rule & invalid rule rejected.
	r := stateful.RuleSpec{ID: "r1", DecisionName: "stf.cov", ClearDecisionName: "stf.clr", ClearFor: time.Minute, Window: 2 * time.Minute, WindowKind: stateful.WindowFixed, MinOccurrences: 2}
	if err := eng.RegisterRule(r); err != nil {
		t.Fatal(err)
	}
	if err := eng.RegisterRule(r); !errors.Is(err, stateful.ErrConflict) {
		t.Fatal("expected ErrConflict dup rule")
	}
	ctx := bindTenant(t, "t-cov")
	if _, err := eng.Ingest(ctx, stateful.Observation{RuleID: "missing", SubjectKey: "s1"}); !errors.Is(err, stateful.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if _, err := eng.Ingest(ctx, stateful.Observation{RuleID: "r1"}); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid empty subject")
	}
	// Exercise fixed window + clear decision + clearFor timer.
	_, _ = eng.Ingest(ctx, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"hot":true,"clear":false}`)})
	res, err := eng.Ingest(ctx, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"hot":true,"clear":false}`)})
	if err != nil || res.State != stateful.StateActive {
		t.Fatalf("expected active after 2 hits, got %+v %v", res, err)
	}
	// ClearDecisionName=false holds Active.
	res2, err := eng.Ingest(ctx, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"hot":false,"clear":false}`)})
	if err != nil || res2.State != stateful.StateActive {
		t.Fatalf("expected active when clear=false, got %+v %v", res2, err)
	}
	// ClearDecisionName=true starts clearFor timer.
	res3, err := eng.Ingest(ctx, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"hot":false,"clear":true}`)})
	if err != nil || res3.State != stateful.StateActive {
		t.Fatalf("expected active during clearFor, got %+v %v", res3, err)
	}
	// Pure heartbeat rule (`absentFor` only).
	_ = eng.RegisterRule(stateful.RuleSpec{ID: "hb", AbsentFor: time.Minute})
	if _, err := eng.Ingest(ctx, stateful.Observation{RuleID: "hb", SubjectKey: "d1"}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Minute)
	n, err := eng.ScanDue(ctx, 10)
	if err != nil || n < 1 {
		t.Fatalf("ScanDue = (%d, %v)", n, err)
	}
	// RunScanner stops cleanly on canceled context.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := eng.RunScanner(cctx, time.Millisecond, 10); err == nil {
		t.Fatal("expected context error from RunScanner")
	}
	// MemoryStore CAS errors.
	if err := ms.UpsertSubjectState(ctx, stateful.SubjectState{RuleID: "r1", SubjectKey: "s1"}, 999); !errors.Is(err, stateful.ErrConflict) {
		t.Fatal("expected ErrConflict")
	}
	if err := ms.UpsertGroupState(ctx, stateful.GroupState{RuleID: "r1", GroupKey: "g1"}, 999); !errors.Is(err, stateful.ErrConflict) {
		t.Fatal("expected ErrConflict")
	}
}
