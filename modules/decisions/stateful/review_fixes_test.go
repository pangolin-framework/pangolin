package stateful_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
)

type trackingLocker struct {
	inner    lock.Locker
	mu       sync.Mutex
	acquired []string
	released []string
}

func (l *trackingLocker) Acquire(ctx context.Context, key string, ttl time.Duration) (lock.Lease, error) {
	lease, err := l.inner.Acquire(ctx, key, ttl)
	if err != nil {
		return lease, err
	}
	l.mu.Lock()
	l.acquired = append(l.acquired, key)
	l.mu.Unlock()
	return &trackingLease{Lease: lease, locker: l, key: key}, nil
}

type trackingLease struct {
	lock.Lease
	locker *trackingLocker
	key    string
}

func (t *trackingLease) Release(ctx context.Context) error {
	t.locker.mu.Lock()
	t.locker.released = append(t.locker.released, t.key)
	t.locker.mu.Unlock()
	return t.Lease.Release(ctx)
}

func (l *trackingLocker) hasReleased(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range l.released {
		if len(k) >= len(substr) && (k == substr || containsStr(k, substr)) {
			return true
		}
	}
	return false
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestStatefulReviewFixes(t *testing.T) {
	ctx := bindTenant(t, "t-1")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	dec, err := decisions.NewService(decisions.Config{Clock: clk})
	must(t, err)
	type in struct {
		Match bool   `json:"match"`
		Clear string `json:"clear,omitempty"`
	}
	spMatch, err := decisions.Define[in, bool]("stf.match")
	must(t, err)
	spMatch = spMatch.WithFallback(func(_ context.Context, i in) (bool, *float64, error) { return i.Match, nil, nil })
	must(t, decisions.RegisterSpec(dec, spMatch))

	spClear, err := decisions.Define[in, bool]("stf.clear", decisions.WithProvider("raw-clear"))
	must(t, err)
	must(t, dec.RegisterProvider(rawClearProvider{}))
	must(t, decisions.RegisterSpec(dec, spClear))

	store := stateful.NewMemoryStore()
	locker := &trackingLocker{inner: lock.NewMemory(lock.WithClock(clk))}
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	must(t, err)
	defer res.Pool().Close()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
		HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	must(t, err)
	eng, err := stateful.NewEngine(stateful.Config{Decisions: dec, Store: store, Locker: locker, UOW: mgr, Clock: clk})
	must(t, err)

	// 1. ClearFor deadband cancels clear; non-bool ClearDecisionName yields CodeTypeMismatch preserving state.
	must(t, eng.RegisterRule(stateful.RuleSpec{
		ID: "hyst", DecisionName: "stf.match", ClearDecisionName: "stf.clear", ClearFor: 10 * time.Second,
	}))
	r1, err := eng.Ingest(ctx, stateful.Observation{RuleID: "hyst", SubjectKey: "s1", Input: json.RawMessage(`{"match":true,"clear":"false"}`)})
	must(t, err)
	if r1.State != stateful.StateActive {
		t.Fatalf("want active, got %v", r1.State)
	}
	// Trigger clear pending.
	_, err = eng.Ingest(ctx, stateful.Observation{RuleID: "hyst", SubjectKey: "s1", Input: json.RawMessage(`{"match":false,"clear":"true"}`)})
	must(t, err)
	st, _, err := store.GetSubjectState(ctx, "hyst", "s1")
	must(t, err)
	if st.ClearSince == nil || st.DueAt == nil {
		t.Fatal("expected ClearSince and DueAt set")
	}
	// Enter deadband (match=false, clear=false) -> must cancel pending clear!
	_, err = eng.Ingest(ctx, stateful.Observation{RuleID: "hyst", SubjectKey: "s1", Input: json.RawMessage(`{"match":false,"clear":"false"}`)})
	must(t, err)
	st, _, err = store.GetSubjectState(ctx, "hyst", "s1")
	must(t, err)
	if st.State != stateful.StateActive || st.ClearSince != nil || st.DueAt != nil {
		t.Fatalf("deadband did not cancel clear: %+v", st)
	}
	// Non-bool ClearDecisionName preserves state and reports CodeTypeMismatch.
	rBad, err := eng.Ingest(ctx, stateful.Observation{RuleID: "hyst", SubjectKey: "s1", Input: json.RawMessage(`{"match":false,"clear":"not-a-bool"}`)})
	must(t, err)
	st, _, err = store.GetSubjectState(ctx, "hyst", "s1")
	must(t, err)
	if !rBad.PreservedUndetermined || rBad.State != stateful.StateActive || st.LastUndeterminedCode != decisions.CodeTypeMismatch || st.State != stateful.StateActive {
		t.Fatalf("non-bool clear res=%+v st=%+v", rBad, st)
	}

	// 2. RuleModeEvent with Window > 0 stays StateInactive.
	must(t, eng.RegisterRule(stateful.RuleSpec{
		ID: "evt", DecisionName: "stf.match", Mode: stateful.RuleModeEvent, Window: time.Minute, MinOccurrences: 2,
	}))
	for range 2 {
		r, err := eng.Ingest(ctx, stateful.Observation{RuleID: "evt", SubjectKey: "e1", Input: json.RawMessage(`{"match":true}`)})
		must(t, err)
		if r.State != stateful.StateInactive {
			t.Fatalf("event rule transitioned to %v, want StateInactive", r.State)
		}
	}

	// 3. RecomputeGroup holds grpLock until root UOW disposes.
	must(t, eng.RegisterRule(stateful.RuleSpec{ID: "grp", DecisionName: "stf.match", GroupBy: "g", MinSubjects: 1}))
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		_, rerr := eng.RecomputeGroup(tx, stateful.SubjectActiveChanged{RuleID: "grp", GroupKey: "g1", OccurredAt: clk.Now()})
		if rerr != nil {
			return rerr
		}
		if locker.hasReleased("grp") {
			t.Fatal("grpLock released before root UOW disposed")
		}
		return errors.New("force rollback")
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	if !locker.hasReleased("grp") {
		t.Fatal("grpLock was not released after root UOW disposed")
	}
}

type rawClearProvider struct{}

func (rawClearProvider) Name() string { return "raw-clear" }
func (rawClearProvider) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsDynamic: true}
}
func (rawClearProvider) ValidateDeclaration(decisions.Declaration) error {
	return nil
}
func (rawClearProvider) Evaluate(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	var p struct {
		Clear string `json:"clear"`
	}
	_ = json.Unmarshal(req.InputJSON, &p)
	if p.Clear == "true" {
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`true`)}
	}
	if p.Clear == "false" {
		return decisions.EvalResponse{ValueJSON: json.RawMessage(`false`)}
	}
	return decisions.EvalResponse{ValueJSON: json.RawMessage(`"not-a-bool"`)}
}
