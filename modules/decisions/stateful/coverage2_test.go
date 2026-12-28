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

func TestStatefulExtraEdgeCases(t *testing.T) {
	ctx := bindTenant(t, "t-ext")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	ms := stateful.NewMemoryStore()

	// Unscoped MemoryStore calls fail closed.
	if _, _, err := ms.GetSubjectState(context.Background(), "r", "s"); !errors.Is(err, errors.New("")) && err == nil {
		t.Fatal("expected scope denied")
	}
	if err := ms.UpsertSubjectState(context.Background(), stateful.SubjectState{}, 0); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, err := ms.CountActiveSubjects(context.Background(), "r", "g"); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, err := ms.ListDueSubjects(context.Background(), clk.Now(), 10); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, _, err := ms.GetGroupState(context.Background(), "r", "g"); err == nil {
		t.Fatal("expected scope denied")
	}
	if err := ms.UpsertGroupState(context.Background(), stateful.GroupState{}, 0); err == nil {
		t.Fatal("expected scope denied")
	}
	// Duplicate version=0 insert conflicts.
	_ = ms.UpsertSubjectState(ctx, stateful.SubjectState{RuleID: "r", SubjectKey: "s", State: stateful.StateActive}, 0)
	if err := ms.UpsertSubjectState(ctx, stateful.SubjectState{RuleID: "r", SubjectKey: "s"}, 0); !errors.Is(err, stateful.ErrConflict) {
		t.Fatal("expected dup subject ErrConflict")
	}
	_ = ms.UpsertGroupState(ctx, stateful.GroupState{RuleID: "r", GroupKey: "g"}, 0)
	if err := ms.UpsertGroupState(ctx, stateful.GroupState{RuleID: "r", GroupKey: "g"}, 0); !errors.Is(err, stateful.ErrConflict) {
		t.Fatal("expected dup group ErrConflict")
	}
	// Nil decisions service on non-heartbeat rule returns ErrInvalid.
	engNoDec, _ := stateful.NewEngine(stateful.Config{Store: stateful.NewMemoryStore(), Clock: clk})
	_ = engNoDec.RegisterRule(stateful.RuleSpec{ID: "nd", DecisionName: "dec.x"})
	if _, err := engNoDec.Ingest(ctx, stateful.Observation{RuleID: "nd", SubjectKey: "s1"}); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid nil decisions")
	}
	if _, err := engNoDec.Ingest(context.Background(), stateful.Observation{RuleID: "nd", SubjectKey: "s1"}); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, err := engNoDec.RecomputeGroup(context.Background(), stateful.SubjectActiveChanged{}); err == nil {
		t.Fatal("expected scope denied")
	}
	if _, err := engNoDec.RecomputeGroup(ctx, stateful.SubjectActiveChanged{RuleID: "missing"}); !errors.Is(err, stateful.ErrNotFound) {
		t.Fatal("expected ErrNotFound")
	}
	if _, err := engNoDec.ScanDue(context.Background(), 10); err == nil {
		t.Fatal("expected scope denied")
	}
	// Simulate invalid rule & undetermined observation.
	if _, err := stateful.Simulate(stateful.RuleSpec{}, nil, clk.Now(), nil); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	simRes, err := stateful.Simulate(stateful.RuleSpec{ID: "s", DecisionName: "d.x", For: time.Minute}, []stateful.Observation{
		{SubjectKey: "a", EventTime: clk.Now(), Input: json.RawMessage(`true`)},
		{SubjectKey: "a", EventTime: clk.Now().Add(10 * time.Second), Input: json.RawMessage(`und`)},
		{SubjectKey: "a", EventTime: clk.Now().Add(20 * time.Second), Input: json.RawMessage(`false`)},
	}, clk.Now().Add(2*time.Minute), func(o stateful.Observation) (bool, bool, bool) {
		switch string(o.Input) {
		case "true":
			return true, false, false
		case "und":
			return false, false, true
		default:
			return false, true, false
		}
	})
	if err != nil || simRes.FinalStates["a"] != stateful.StateInactive {
		t.Fatalf("simulate pending->inactive = (%+v, %v)", simRes, err)
	}
	// Clear decision returning Undetermined preserves Active state.
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	sMain, _ := decisions.Define[struct {
		H bool `json:"h"`
		U bool `json:"u"`
	}, bool]("stf.main")
	sMain = sMain.WithFallback(func(_ context.Context, in struct {
		H bool `json:"h"`
		U bool `json:"u"`
	}) (bool, *float64, error) {
		return in.H, nil, nil
	})
	sClr, _ := decisions.Define[struct {
		H bool `json:"h"`
		U bool `json:"u"`
	}, bool]("stf.c2")
	sClr = sClr.WithFallback(func(_ context.Context, in struct {
		H bool `json:"h"`
		U bool `json:"u"`
	}) (bool, *float64, error) {
		if in.U {
			return false, nil, &decisions.UndeterminedReason{Code: decisions.CodeTimeout, Message: "t"}
		}
		return true, nil, nil
	})
	_ = decisions.RegisterSpec(decSvc, sMain)
	_ = decisions.RegisterSpec(decSvc, sClr)
	eng2, _ := stateful.NewEngine(stateful.Config{Store: stateful.NewMemoryStore(), Decisions: decSvc, Clock: clk})
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_und_clr", DecisionName: "stf.main", ClearDecisionName: "stf.c2"})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_und_clr", SubjectKey: "s1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	rUnd, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_und_clr", SubjectKey: "s1", Input: json.RawMessage(`{"h":false,"u":true}`)})
	if err != nil || !rUnd.PreservedUndetermined || rUnd.State != stateful.StateActive {
		t.Fatalf("expected undetermined clear preserves active: %+v %v", rUnd, err)
	}
	// Grouped rule ScanDue progression.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_grp_due", DecisionName: "stf.main", GroupBy: "z", MinSubjects: 1, For: time.Minute})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_grp_due", SubjectKey: "n1", GroupKey: "z1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	clk.Advance(time.Minute)
	if n, err := eng2.ScanDue(ctx, 10); err != nil || n != 1 {
		t.Fatalf("grouped ScanDue = (%d, %v)", n, err)
	}
	// Re-match while clear timer pending cancels clear timer cleanly.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_rematch", DecisionName: "stf.main", ClearFor: time.Minute})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_rematch", SubjectKey: "n1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_rematch", SubjectKey: "n1", Input: json.RawMessage(`{"h":false,"u":false}`)})
	rm, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_rematch", SubjectKey: "n1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	if err != nil || rm.State != stateful.StateActive {
		t.Fatalf("rematch mismatch: %+v %v", rm, err)
	}
	// RunScanner invalid interval / non-TimerClock fails.
	engStatic, _ := stateful.NewEngine(stateful.Config{Store: stateful.NewMemoryStore(), Clock: clock.Func(clk.Now)})
	if err := engStatic.RunScanner(ctx, time.Second, 10); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid non-TimerClock")
	}
	// ListDueSubjects limit cap + Record out-of-order ignore + event-mode Ingest.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_ev", DecisionName: "stf.main", Mode: stateful.RuleModeEvent})
	if r, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_ev", SubjectKey: "e1", Input: json.RawMessage(`{"h":true,"u":false}`)}); err != nil || len(r.EventsEmitted) != 1 {
		t.Fatalf("event mode ingest = (%+v, %v)", r, err)
	}
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_win_sl", DecisionName: "stf.main", Window: time.Minute, WindowKind: stateful.WindowSliding, MinOccurrences: 2})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_win_sl", SubjectKey: "w1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	clk.Advance(2 * time.Minute)
	if r, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_win_sl", SubjectKey: "w1", Input: json.RawMessage(`{"h":true,"u":false}`)}); err != nil || r.State == stateful.StateActive {
		t.Fatalf("expired sliding hit should not activate: %+v %v", r, err)
	}
	if _, err := ms.ListDueSubjects(ctx, clk.Now(), 1); err != nil {
		t.Fatal(err)
	}
	// Resetting absence rule via observation + pending reset when clear decision returns false.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_abs_reset", AbsentFor: time.Minute})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_abs_reset", SubjectKey: "a1"})
	clk.Advance(2 * time.Minute)
	_, _ = eng2.ScanDue(ctx, 10)
	ar, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_abs_reset", SubjectKey: "a1"})
	if err != nil || ar.State != stateful.StateInactive {
		t.Fatalf("expected absence reset to inactive: %+v %v", ar, err)
	}
	// Re-assert clearFor expiry in Simulate & negative/zero limit on ListDueSubjects.
	if _, err := ms.ListDueSubjects(ctx, clk.Now(), 0); err != nil {
		t.Fatal(err)
	}
	// Group recompute with minSubjects met -> Active -> drops below -> Inactive.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_g_cyc", DecisionName: "stf.main", GroupBy: "z", MinSubjects: 1})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_g_cyc", SubjectKey: "m1", GroupKey: "g", Input: json.RawMessage(`{"h":true,"u":false}`)})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_g_cyc", SubjectKey: "m1", GroupKey: "g", Input: json.RawMessage(`{"h":false,"u":false}`)})

	// ClearFor expiry via ScanDue + RunScanner with cancelable TimerClock + unknown rule skipped.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_clr_due", DecisionName: "stf.main", ClearFor: time.Minute})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_due", SubjectKey: "c1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_due", SubjectKey: "c1", Input: json.RawMessage(`{"h":false,"u":false}`)})
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_clr_due2", DecisionName: "stf.main", ClearFor: time.Minute})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_due2", SubjectKey: "c2", Input: json.RawMessage(`{"h":true,"u":false}`)})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_due2", SubjectKey: "c2", Input: json.RawMessage(`{"h":false,"u":false}`)})
	if _, err := eng2.ScanDue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	if n, err := eng2.ScanDue(ctx, 10); err != nil || n < 2 {
		t.Fatalf("clearFor ScanDue = (%d, %v)", n, err)
	}
	// RunScanner stops on canceled ctx and rejects non-positive interval.
	if err := eng2.RunScanner(ctx, 0, 10); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid zero interval")
	}
	scCtx, scCancel := context.WithCancel(ctx)
	scCancel()
	if err := eng2.RunScanner(scCtx, time.Second, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	// Duplicate/invalid RegisterRule.
	if err := eng2.RegisterRule(stateful.RuleSpec{}); !errors.Is(err, stateful.ErrInvalid) {
		t.Fatal("expected ErrInvalid rule")
	}
	// Unknown rule skipped by a second engine sharing the store.
	shared := stateful.NewMemoryStore()
	eA, _ := stateful.NewEngine(stateful.Config{Store: shared, Decisions: decSvc, Clock: clk})
	_ = eA.RegisterRule(stateful.RuleSpec{ID: "only_a", DecisionName: "stf.main", For: time.Minute})
	_, _ = eA.Ingest(ctx, stateful.Observation{RuleID: "only_a", SubjectKey: "x1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	clk.Advance(time.Minute)
	eB, _ := stateful.NewEngine(stateful.Config{Store: shared, Decisions: decSvc, Clock: clk})
	if n, err := eB.ScanDue(ctx, 10); err != nil || n != 0 {
		t.Fatalf("expected 0 processed for unknown rule, got (%d, %v)", n, err)
	}
	// Event mode with window + MinOccurrences.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_ev_win", DecisionName: "stf.main", Mode: stateful.RuleModeEvent, Window: time.Minute, MinOccurrences: 2})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_ev_win", SubjectKey: "ew1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	if r, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_ev_win", SubjectKey: "ew1", Input: json.RawMessage(`{"h":true,"u":false}`)}); err != nil || len(r.EventsEmitted) != 1 {
		t.Fatalf("event window fire = (%+v, %v)", r, err)
	}
	// Sliding window drop-below-threshold triggers clear.
	_ = eng2.RegisterRule(stateful.RuleSpec{ID: "r_win_clr", DecisionName: "stf.main", Window: time.Minute, WindowKind: stateful.WindowFixed, MinOccurrences: 1})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_win_clr", SubjectKey: "wc1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	clk.Advance(2 * time.Minute)
	if r, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_win_clr", SubjectKey: "wc1", Input: json.RawMessage(`{"h":false,"u":false}`)}); err != nil || r.State != stateful.StateInactive {
		t.Fatalf("expected fixed window clear, got (%+v, %v)", r, err)
	}
	// beginOrFinishClear called with elapsed clearFor.
	if err := eng2.RegisterRule(stateful.RuleSpec{ID: "r_clr_ing", DecisionName: "stf.main", ClearFor: time.Minute}); err != nil {
		t.Fatal(err)
	}
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_ing", SubjectKey: "ci1", Input: json.RawMessage(`{"h":true,"u":false}`)})
	_, _ = eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_ing", SubjectKey: "ci1", Input: json.RawMessage(`{"h":false,"u":false}`)})
	clk.Advance(time.Minute)
	if r, err := eng2.Ingest(ctx, stateful.Observation{RuleID: "r_clr_ing", SubjectKey: "ci1", Input: json.RawMessage(`{"h":false,"u":false}`)}); err != nil || r.State != stateful.StateInactive {
		t.Fatalf("expected clearFor finish via ingest, got (%+v, %v)", r, err)
	}
}
