package stateful_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func bindTenant(t testing.TB, tenant string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, tenant, true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type captureOutbox struct {
	mu     sync.Mutex
	events []stateful.ConditionEvent
}

func (c *captureOutbox) EmitConditionEvent(_ context.Context, ev stateful.ConditionEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, ev)
	return nil
}

func TestStatefulAllEightRuleTypesAndSimulate(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// 1. State-based + 7. Clear hysteresis (`for` + `clearFor` = 8. Composite).
	compRule := stateful.RuleSpec{
		ID:           "overheat",
		DecisionName: "device.hot",
		For:          2 * time.Minute,
		ClearFor:     1 * time.Minute,
		TimeMode:     stateful.TimeModeEvent,
		WatermarkLag: 10 * time.Second,
	}
	sim, err := stateful.Simulate(compRule, []stateful.Observation{
		{SubjectKey: "d1", EventTime: t0, Input: json.RawMessage(`true`)},
		{SubjectKey: "d1", EventTime: t0.Add(3 * time.Minute), Input: json.RawMessage(`false`)},
	}, t0.Add(5*time.Minute), func(obs stateful.Observation) (bool, bool, bool) {
		v := string(obs.Input) == "true"
		return v, !v, false
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sim.Events) != 2 || sim.Events[0].EventType != stateful.EventConditionStarted || sim.Events[1].EventType != stateful.EventConditionEnded {
		t.Fatalf("composite simulate events = %+v", sim.Events)
	}
	if sim.FinalStates["d1"] != stateful.StateInactive {
		t.Fatalf("final state = %s, want inactive", sim.FinalStates["d1"])
	}

	// 2. Event-based discrete hit.
	evRule := stateful.RuleSpec{ID: "spike", DecisionName: "device.spike", Mode: stateful.RuleModeEvent}
	evSim, err := stateful.Simulate(evRule, []stateful.Observation{
		{SubjectKey: "d1", EventTime: t0},
		{SubjectKey: "d1", EventTime: t0.Add(time.Second)},
	}, t0.Add(time.Minute), func(stateful.Observation) (bool, bool, bool) { return true, false, false })
	if err != nil || len(evSim.Events) != 2 {
		t.Fatalf("event rule sim = (%+v, %v)", evSim, err)
	}

	// 4. Absence (`absentFor`).
	absRule := stateful.RuleSpec{ID: "heartbeat", AbsentFor: 5 * time.Minute}
	absSim, err := stateful.Simulate(absRule, []stateful.Observation{
		{SubjectKey: "d1", EventTime: t0},
		{SubjectKey: "d1", EventTime: t0.Add(10 * time.Minute)},
	}, t0.Add(12*time.Minute), nil)
	if err != nil || len(absSim.Events) != 2 || absSim.Events[0].EventType != stateful.EventConditionStarted || absSim.Events[1].EventType != stateful.EventConditionEnded {
		t.Fatalf("absence rule sim = (%+v, %v)", absSim, err)
	}

	// 5. Window count (`window` + `minOccurrences`).
	winRule := stateful.RuleSpec{ID: "flaps", DecisionName: "device.flap", Window: 5 * time.Minute, MinOccurrences: 3}
	winSim, err := stateful.Simulate(winRule, []stateful.Observation{
		{SubjectKey: "d1", EventTime: t0},
		{SubjectKey: "d1", EventTime: t0.Add(time.Minute)},
		{SubjectKey: "d1", EventTime: t0.Add(2 * time.Minute)},
	}, t0.Add(3*time.Minute), func(stateful.Observation) (bool, bool, bool) { return true, false, false })
	if err != nil || len(winSim.Events) != 1 || winSim.Events[0].EventType != stateful.EventConditionStarted {
		t.Fatalf("window rule sim = (%+v, %v)", winSim, err)
	}
}

func TestStatefulUndeterminedPreservesStateAndEventTimeOutOfOrder(t *testing.T) {
	ctx := bindTenant(t, "t-1")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	spec, _ := decisions.Define[struct {
		Hot bool `json:"hot"`
		Und bool `json:"und"`
	}, bool]("sensor.hot")
	spec = spec.WithFallback(func(_ context.Context, in struct {
		Hot bool `json:"hot"`
		Und bool `json:"und"`
	}) (bool, *float64, error) {
		if in.Und {
			return false, nil, &decisions.UndeterminedReason{Code: decisions.CodeProviderUnavailable, Message: "offline"}
		}
		return in.Hot, nil, nil
	})
	_ = decisions.RegisterSpec(decSvc, spec)
	outbox := &captureOutbox{}
	eng, err := stateful.NewEngine(stateful.Config{
		Store:     stateful.NewMemoryStore(),
		Decisions: decSvc,
		Outbox:    outbox,
		Clock:     clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = eng.RegisterRule(stateful.RuleSpec{
		ID: "hot", DecisionName: "sensor.hot",
		TimeMode: stateful.TimeModeEvent, WatermarkLag: 5 * time.Second,
	})

	// Transition Inactive -> Active.
	r1, err := eng.Ingest(ctx, stateful.Observation{RuleID: "hot", SubjectKey: "s1", EventTime: clk.Now(), Input: json.RawMessage(`{"hot":true,"und":false}`)})
	if err != nil || r1.State != stateful.StateActive || len(r1.EventsEmitted) != 1 {
		t.Fatalf("r1 = (%+v, %v)", r1, err)
	}
	// Undetermined observation MUST preserve Active without clearing!
	r2, err := eng.Ingest(ctx, stateful.Observation{RuleID: "hot", SubjectKey: "s1", EventTime: clk.Now().Add(time.Second), Input: json.RawMessage(`{"hot":false,"und":true}`)})
	if err != nil || r2.State != stateful.StateActive || !r2.PreservedUndetermined || len(outbox.events) != 1 {
		t.Fatalf("undetermined corrupted state: r2=%+v err=%v events=%d", r2, err, len(outbox.events))
	}
	// Late EventTime beyond WatermarkLag MUST be ignored!
	r3, err := eng.Ingest(ctx, stateful.Observation{RuleID: "hot", SubjectKey: "s1", EventTime: clk.Now().Add(-30 * time.Second), Input: json.RawMessage(`{"hot":false,"und":false}`)})
	if err != nil || !r3.IgnoredOutOfOrder || r3.State != stateful.StateActive || len(outbox.events) != 1 {
		t.Fatalf("late event corrupted state: r3=%+v err=%v events=%d", r3, err, len(outbox.events))
	}
}

func TestStatefulGroupLockRecomputeConcurrentNoDrift(t *testing.T) {
	ctx := bindTenant(t, "t-grp")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	spec, _ := decisions.Define[struct {
		Hot bool `json:"hot"`
	}, bool]("node.hot")
	spec = spec.WithFallback(func(_ context.Context, in struct {
		Hot bool `json:"hot"`
	}) (bool, *float64, error) {
		return in.Hot, nil, nil
	})
	_ = decisions.RegisterSpec(decSvc, spec)
	store := stateful.NewMemoryStore()
	outbox := &captureOutbox{}
	eng, err := stateful.NewEngine(stateful.Config{
		Store:     store,
		Decisions: decSvc,
		Outbox:    outbox,
		Clock:     clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = eng.RegisterRule(stateful.RuleSpec{
		ID: "rack_overheat", DecisionName: "node.hot", GroupBy: "rack", MinSubjects: 3,
	})

	// 10 goroutines concurrently flip 10 distinct subjects in the same group behind a barrier.
	const n = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := eng.Ingest(ctx, stateful.Observation{
				RuleID: "rack_overheat", SubjectKey: fmt.Sprintf("srv-%d", idx), GroupKey: "rack-A",
				Input: json.RawMessage(`{"hot":true}`),
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ingest failed: %v", err)
	}
	gs, ok, err := store.GetGroupState(ctx, "rack_overheat", "rack-A")
	if err != nil || !ok || gs.State != stateful.StateActive || gs.ActiveCount != n {
		t.Fatalf("group state drift detected: ok=%v gs=%+v err=%v", ok, gs, err)
	}
	if len(outbox.events) != 1 || !outbox.events[0].IsGroup || outbox.events[0].TransitionSeq != 1 {
		t.Fatalf("expected exactly 1 group ConditionStarted event, got %+v", outbox.events)
	}
	// Drop 8 subjects back to false -> ActiveCount recomputes to 2 < 3 -> group ends.
	for i := range 8 {
		if _, err := eng.Ingest(ctx, stateful.Observation{
			RuleID: "rack_overheat", SubjectKey: fmt.Sprintf("srv-%d", i), GroupKey: "rack-A",
			Input: json.RawMessage(`{"hot":false}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	gs2, _, _ := store.GetGroupState(ctx, "rack_overheat", "rack-A")
	if gs2.State != stateful.StateInactive || gs2.ActiveCount != 2 || len(outbox.events) != 2 || outbox.events[1].EventType != stateful.EventConditionEnded {
		t.Fatalf("group clear mismatch: gs=%+v events=%+v", gs2, outbox.events)
	}
}

func TestStatefulScanDueAdvancesPendingAndClearFor(t *testing.T) {
	ctx := bindTenant(t, "t-due")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	spec, _ := decisions.Define[struct {
		Hot bool `json:"hot"`
	}, bool]("dev.hot")
	spec = spec.WithFallback(func(_ context.Context, in struct {
		Hot bool `json:"hot"`
	}) (bool, *float64, error) {
		return in.Hot, nil, nil
	})
	_ = decisions.RegisterSpec(decSvc, spec)
	outbox := &captureOutbox{}
	eng, _ := stateful.NewEngine(stateful.Config{
		Store: stateful.NewMemoryStore(), Decisions: decSvc, Outbox: outbox, Clock: clk,
	})
	_ = eng.RegisterRule(stateful.RuleSpec{ID: "r1", DecisionName: "dev.hot", For: 2 * time.Minute, ClearFor: time.Minute})
	r, err := eng.Ingest(ctx, stateful.Observation{RuleID: "r1", SubjectKey: "d1", Input: json.RawMessage(`{"hot":true}`)})
	if err != nil || r.State != stateful.StatePending {
		t.Fatalf("expected pending, got %+v %v", r, err)
	}
	clk.Advance(2 * time.Minute)
	n, err := eng.ScanDue(ctx, 10)
	if err != nil || n != 1 || len(outbox.events) != 1 || outbox.events[0].EventType != stateful.EventConditionStarted {
		t.Fatalf("ScanDue start = (%d, %v, %+v)", n, err, outbox.events)
	}
	r2, err := eng.Ingest(ctx, stateful.Observation{RuleID: "r1", SubjectKey: "d1", Input: json.RawMessage(`{"hot":false}`)})
	if err != nil || r2.State != stateful.StateActive {
		t.Fatalf("expected hysteresis still active, got %+v %v", r2, err)
	}
	clk.Advance(time.Minute)
	n2, err := eng.ScanDue(ctx, 10)
	if err != nil || n2 != 1 || len(outbox.events) != 2 || outbox.events[1].EventType != stateful.EventConditionEnded {
		t.Fatalf("ScanDue clear = (%d, %v, %+v)", n2, err, outbox.events)
	}
}

type localBusResource struct{ bus *local.Bus }
type localBusTx struct{ q *local.Queue }

func (r localBusResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	ctx, q := r.bus.Attach(ctx)
	return ctx, localBusTx{q: q}, nil
}
func (t localBusTx) BeforeCommit(ctx context.Context) error { return t.q.Drain(ctx, nil) }
func (t localBusTx) Commit(context.Context) error           { return nil }
func (t localBusTx) Rollback(context.Context) error         { return nil }

func TestStatefulLocalBusStage2Recompute(t *testing.T) {
	ctx := bindTenant(t, "t-bus")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	decSvc, _ := decisions.NewService(decisions.Config{Clock: clk})
	spec, _ := decisions.Define[struct {
		Hot bool `json:"hot"`
	}, bool]("bus.hot")
	spec = spec.WithFallback(func(_ context.Context, in struct {
		Hot bool `json:"hot"`
	}) (bool, *float64, error) {
		return in.Hot, nil, nil
	})
	_ = decisions.RegisterSpec(decSvc, spec)
	store := stateful.NewMemoryStore()
	outbox := &captureOutbox{}
	var eng *stateful.Engine
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, local.Handler{
		Event:  stateful.SubjectActiveChanged{},
		Handle: func(c context.Context, ev any) error { return eng.HandleLocalEvent(c, ev) },
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(localBusResource{bus: bus}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng, err = stateful.NewEngine(stateful.Config{
		Store: store, Decisions: decSvc, Outbox: outbox, Clock: clk, UOW: mgr,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.SetLocalBus(bus)
	if err := eng.RegisterRule(stateful.RuleSpec{ID: "grp_bus", DecisionName: "bus.hot", GroupBy: "zone", MinSubjects: 2}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"s1", "s2"} {
		if _, err := eng.Ingest(ctx, stateful.Observation{
			RuleID: "grp_bus", SubjectKey: s, GroupKey: "z1", Input: json.RawMessage(`{"hot":true}`),
		}); err != nil {
			t.Fatalf("Ingest(%s): %v", s, err)
		}
	}
	if len(outbox.events) != 1 || !outbox.events[0].IsGroup || outbox.events[0].ActiveCount != 2 {
		t.Fatalf("expected 1 group event with count 2 via local.Bus, got %+v", outbox.events)
	}
	if err := eng.HandleLocalEvent(ctx, "ignored"); err != nil {
		t.Fatalf("unexpected error for unrelated event: %v", err)
	}
}

func BenchmarkStatefulSimulate(b *testing.B) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rule := stateful.RuleSpec{ID: "bench", DecisionName: "d.hot", For: time.Minute, ClearFor: 30 * time.Second}
	obs := []stateful.Observation{
		{SubjectKey: "s1", EventTime: t0, Input: json.RawMessage(`true`)},
		{SubjectKey: "s1", EventTime: t0.Add(2 * time.Minute), Input: json.RawMessage(`false`)},
	}
	b.ResetTimer()
	for range b.N {
		if _, err := stateful.Simulate(rule, obs, t0.Add(3*time.Minute), func(o stateful.Observation) (bool, bool, bool) {
			v := string(o.Input) == "true"
			return v, !v, false
		}); err != nil {
			b.Fatal(err)
		}
	}
}
