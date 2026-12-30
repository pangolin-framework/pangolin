package stateful_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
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

func TestLeaseReuseAcrossIngestAndScan(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "local_bus"}[queued], func(t *testing.T) {
			// Each root has its own UOW deadline. Only the competing root
			// should consume the short contention timeout.
			ctx := bindTenant(t, "t-1")
			clk := clock.NewSentinelFake()
			dec, e := decisions.NewService(decisions.Config{Clock: clk})
			must(t, e)
			sp, e := decisions.Define[bool, bool]("g.live")
			must(t, e)
			sp = sp.WithFallback(func(_ context.Context, x bool) (bool, *float64, error) { return x, nil, nil })
			must(t, decisions.RegisterSpec(dec, sp))
			locker := &trackingLocker{inner: lock.NewMemory(lock.WithClock(clk))}
			st := stateful.NewMemoryStore()
			var eng *stateful.Engine
			bus, e := local.NewBus(local.Limits{MaxEventsPerUOW: 32, MaxDispatchDepth: 4}, local.Handler{Event: stateful.SubjectActiveChanged{}, Handle: func(c context.Context, ev any) error { return eng.HandleLocalEvent(c, ev) }})
			must(t, e)
			mgr, e := uow.NewManager(localBusResource{bus: bus}, uow.DefaultOptions{DefaultTimeout: 3 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2})
			must(t, e)
			eng, e = stateful.NewEngine(stateful.Config{Store: st, Locker: locker, Decisions: dec, UOW: mgr, Clock: clk})
			must(t, e)
			if queued {
				eng.SetLocalBus(bus)
			}
			must(t, eng.RegisterRule(stateful.RuleSpec{ID: "live", DecisionName: "g.live", GroupBy: "g", MinSubjects: 2, For: time.Second}))
			opts := uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}
			must(t, mgr.Within(ctx, opts, func(tx context.Context) error {
				for _, id := range []string{"s1", "s2", "s1"} {
					if err := mgr.Within(tx, opts, func(child context.Context) error {
						_, err := eng.Ingest(child, stateful.Observation{RuleID: "live", SubjectKey: id, GroupKey: "A", Input: json.RawMessage("true")})
						return err
					}); err != nil {
						return err
					}
				}
				clk.Advance(time.Second)
				n, err := eng.ScanDue(tx, 10)
				if n != 2 || err != nil {
					t.Fatalf("scan=%d %v", n, err)
				}
				if len(locker.released) != 0 {
					t.Fatal("lease released before commit")
				}
				// A separate root cannot borrow this transaction's lease.
				other, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
				defer cancel()
				_, err = eng.Ingest(other, stateful.Observation{RuleID: "live", SubjectKey: "s1", GroupKey: "A", Input: json.RawMessage("true")})
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("other root %v", err)
				}
				return nil
			}))
			if len(locker.acquired) != 3 || len(locker.released) != 3 {
				t.Fatalf("acquired %v released %v", locker.acquired, locker.released)
			}
			g, found, e := st.GetGroupState(ctx, "live", "A")
			must(t, e)
			if !found || g.ActiveCount != 2 || g.State != stateful.StateActive {
				t.Fatalf("group %+v", g)
			}
			_, e = eng.Ingest(ctx, stateful.Observation{RuleID: "live", SubjectKey: "s1", GroupKey: "B", Input: json.RawMessage("true")})
			must(t, e)
			g, _, e = st.GetGroupState(ctx, "live", "A")
			must(t, e)
			if g.ActiveCount != 1 {
				t.Fatal("group not recomputed")
			}
			obs := stateful.Observation{RuleID: "live", SubjectKey: "expired", GroupKey: "A", Input: json.RawMessage("true")}
			err := mgr.Within(ctx, opts, func(tx context.Context) error {
				if _, err := eng.Ingest(tx, obs); err != nil {
					return err
				}
				clk.Advance(time.Minute)
				if _, err := eng.Ingest(tx, obs); !errors.Is(err, lock.ErrLeaseLost) {
					t.Fatalf("expired lease: %v", err)
				}
				return nil // swallowing the error must still force rollback
			})
			if err == nil {
				t.Fatal("committed after losing lease")
			}
			_, e = eng.Ingest(ctx, obs)
			must(t, e)

		})
	}
}

func TestSubjectLeaseAcrossLocalDispatch(t *testing.T) {
	for _, scan := range []bool{false, true} {
		for _, outer := range []bool{false, true} {
			name := map[bool]string{false: "ingest", true: "scan"}[scan] + map[bool]string{false: "/engine", true: "/caller"}[outer]
			t.Run(name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(bindTenant(t, "t-1"), 5*time.Second)
				defer cancel()
				clk := clock.NewSentinelFake()
				dec, e := decisions.NewService(decisions.Config{Clock: clk})
				must(t, e)
				spec, e := decisions.Define[bool, bool]("rack.hot")
				must(t, e)
				spec = spec.WithFallback(func(_ context.Context, x bool) (bool, *float64, error) { return x, nil, nil })
				must(t, decisions.RegisterSpec(dec, spec))
				obs := stateful.Observation{RuleID: "rack", SubjectKey: "one", GroupKey: "A", Input: json.RawMessage("true")}
				var eng *stateful.Engine
				locker := &trackingLocker{inner: lock.NewMemory(lock.WithClock(clk))}
				store := stateful.NewMemoryStore()
				var events int
				var reentryErr error
				bus, e := local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4}, local.Handler{Event: stateful.SubjectActiveChanged{}, Handle: func(tx context.Context, ev any) error {
					events++
					if err := eng.HandleLocalEvent(tx, ev); err != nil {
						return err
					}
					// A separate owner must not be able to take the subject during dispatch.
					key := locker.acquired[len(locker.acquired)-2]
					blocked := make(chan error, 1)
					go func() { _, err := locker.inner.Acquire(ctx, key, time.Second); blocked <- err }()
					if err := <-blocked; !errors.Is(err, lock.ErrNotAcquired) {
						return errors.New("partition released during dispatch")
					}
					child, stop := context.WithTimeout(tx, 500*time.Millisecond)
					defer stop()
					_, reentryErr = eng.Ingest(child, obs)
					return reentryErr
				}})
				must(t, e)
				mgr, e := uow.NewManager(localBusResource{bus: bus}, uow.DefaultOptions{DefaultTimeout: 3 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2})
				must(t, e)
				eng, e = stateful.NewEngine(stateful.Config{Decisions: dec, Store: store, Locker: locker, UOW: mgr, Clock: clk, LocalBus: bus})
				must(t, e)
				rule := stateful.RuleSpec{ID: "rack", DecisionName: "rack.hot", GroupBy: "group", MinSubjects: 1}
				if scan {
					rule.For = time.Second
				}
				must(t, eng.RegisterRule(rule))
				ingest := func(c context.Context) error { _, err := eng.Ingest(c, obs); return err }
				run := ingest
				if scan {
					must(t, ingest(ctx))
					clk.Advance(time.Second)
					run = func(c context.Context) error {
						n, err := eng.ScanDue(c, 1)
						if err == nil && n != 1 {
							return errors.New("expected one due subject")
						}
						return err
					}
				}
				execute := func(fn func(context.Context) error) error {
					if outer {
						return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn)
					}
					return fn(ctx)
				}
				before := len(locker.acquired)
				for _, active := range []bool{true, false} {
					if !active {
						obs.Input = json.RawMessage("false")
						run = ingest
					}
					err := execute(run)
					if err != nil || reentryErr != nil {
						t.Fatalf("reentry=%v transaction=%v", reentryErr, err)
					}
					g, found, err := store.GetGroupState(ctx, "rack", "A")
					must(t, err)
					if !found || (g.State == stateful.StateActive) != active || g.ActiveCount != map[bool]int64{false: 0, true: 1}[active] {
						t.Fatalf("group=%+v", g)
					}
					before += 2
					if len(locker.acquired) != before || len(locker.released) != before {
						t.Fatalf("acquired=%v released=%v", locker.acquired, locker.released)
					}
				}
				if events != 2 {
					t.Fatalf("events=%d", events)
				}
			})
		}
	}
}

type dueUOWSpyStore struct {
	stateful.Store
	mu     sync.Mutex
	inUOW  bool
	mode   uow.AccessMode
	uowID  string
	called int
}

func (s *dueUOWSpyStore) ListDueSubjects(ctx context.Context, now time.Time, limit int) ([]stateful.SubjectState, error) {
	sc, ok := uow.Current(ctx)
	s.mu.Lock()
	s.called++
	s.inUOW = ok
	if ok {
		s.mode = sc.Options().Mode
		s.uowID = sc.ID()
	} else {
		s.mode = uow.AccessDefault
		s.uowID = ""
	}
	s.mu.Unlock()
	if !ok {
		return nil, errors.New("ListDueSubjects called without active UOW")
	}
	return s.Store.ListDueSubjects(ctx, now, limit)
}

func TestScanDueEntersReadOnlyUOWForListDueSubjects(t *testing.T) {
	ctx := bindTenant(t, "t-1")
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	dec, err := decisions.NewService(decisions.Config{Clock: clk})
	must(t, err)
	type in struct {
		Match bool `json:"match"`
	}
	sp, err := decisions.Define[in, bool]("due.check")
	must(t, err)
	sp = sp.WithFallback(func(_ context.Context, i in) (bool, *float64, error) { return i.Match, nil, nil })
	must(t, decisions.RegisterSpec(dec, sp))

	res, err := sqlite.Open(sqlite.Config{Path: "stateful_due_uow", Memory: true, MaxOpen: 4})
	must(t, err)
	defer res.Pool().Close()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
		HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	must(t, err)
	spy := &dueUOWSpyStore{Store: stateful.NewMemoryStore()}
	eng, err := stateful.NewEngine(stateful.Config{Decisions: dec, Store: spy, UOW: mgr, Clock: clk})
	must(t, err)
	must(t, eng.RegisterRule(stateful.RuleSpec{ID: "r-due", DecisionName: "due.check", For: 5 * time.Second}))

	_, err = eng.Ingest(ctx, stateful.Observation{RuleID: "r-due", SubjectKey: "s1", Input: json.RawMessage(`{"match":true}`)})
	must(t, err)
	clk.Advance(6 * time.Second)

	n, err := eng.ScanDue(ctx, 10)
	if err != nil || n != 1 || !spy.inUOW || spy.mode != uow.ReadOnly {
		t.Fatalf("ScanDue outside UOW = (n=%d, err=%v, inUOW=%v, mode=%v), want (1, nil, true, ReadOnly)", n, err, spy.inUOW, spy.mode)
	}
	st, ok, err := spy.Store.GetSubjectState(ctx, "r-due", "s1")
	must(t, err)
	if !ok || st.State != stateful.StateActive {
		t.Fatalf("subject state = %+v (ok=%v), want StateActive", st, ok)
	}

	var outerID string
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		sc, _ := uow.Current(txCtx)
		outerID = sc.ID()
		_, serr := eng.ScanDue(txCtx, 10)
		return serr
	})
	must(t, err)
	if !spy.inUOW || spy.uowID != outerID {
		t.Fatalf("ScanDue inside RW UOW used id=%q, want outer %q", spy.uowID, outerID)
	}
}

type fakeScopeProvider struct{ kind string }

func (p fakeScopeProvider) Kinds() []string { return []string{p.kind} }
func (p fakeScopeProvider) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Principal: pr, Ref: ref, AuthorityRevision: "v1"}, nil
}
func (fakeScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindCustomScope(t *testing.T, tenant, kind, id string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, tenant, true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn}, fakeScopeProvider{kind: kind})
	must(t, err)
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: kind, ID: id})
	must(t, err)
	return ctx
}

func TestStatefulIdempotencyAndLockKeysAreScopeAndColonCollisionFree(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	dec, err := decisions.NewService(decisions.Config{Clock: clk})
	must(t, err)
	type in struct {
		Match bool `json:"match"`
	}
	sp, err := decisions.Define[in, bool]("col.check")
	must(t, err)
	sp = sp.WithFallback(func(_ context.Context, i in) (bool, *float64, error) { return i.Match, nil, nil })
	must(t, decisions.RegisterSpec(dec, sp))

	store := stateful.NewMemoryStore()
	locker := &trackingLocker{inner: lock.NewMemory(lock.WithClock(clk))}
	eng, err := stateful.NewEngine(stateful.Config{Decisions: dec, Store: store, Locker: locker, Clock: clk})
	must(t, err)
	must(t, eng.RegisterRule(stateful.RuleSpec{ID: "r1", DecisionName: "col.check"}))
	must(t, eng.RegisterRule(stateful.RuleSpec{ID: "r1-grp", DecisionName: "col.check", GroupBy: "g", MinSubjects: 1}))
	must(t, eng.RegisterRule(stateful.RuleSpec{ID: "r1-for", DecisionName: "col.check", For: 2 * time.Second}))

	idemSeen := map[string]string{}
	recordIdem := func(label string, evs []stateful.ConditionEvent) {
		t.Helper()
		if len(evs) == 0 {
			t.Fatalf("%s emitted no events", label)
		}
		for _, ev := range evs {
			if prev, dup := idemSeen[ev.IdempotencyKey]; dup {
				t.Errorf("IdempotencyKey collision %q between %s and %s", ev.IdempotencyKey, prev, label)
			}
			idemSeen[ev.IdempotencyKey] = label
		}
	}

	// 1. Same tenant, two distinct org scopes: Ingest (ungrouped + grouped) and ScanDue must produce distinct keys.
	orgA := bindCustomScope(t, "t-1", "org", "org-a")
	orgB := bindCustomScope(t, "t-1", "org", "org-b")
	for _, sc := range []struct {
		name string
		ctx  context.Context
	}{{"org-a", orgA}, {"org-b", orgB}} {
		r, err := eng.Ingest(sc.ctx, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"match":true}`)})
		must(t, err)
		recordIdem(sc.name+"/ungrouped", r.EventsEmitted)

		rg, err := eng.Ingest(sc.ctx, stateful.Observation{RuleID: "r1-grp", SubjectKey: "s1", GroupKey: "west", Input: json.RawMessage(`{"match":true}`)})
		must(t, err)
		recordIdem(sc.name+"/grouped", rg.EventsEmitted)

		_, err = eng.Ingest(sc.ctx, stateful.Observation{RuleID: "r1-for", SubjectKey: "s1", Input: json.RawMessage(`{"match":true}`)})
		must(t, err)
	}
	var scanEvs []stateful.ConditionEvent
	obsEng, err := stateful.NewEngine(stateful.Config{
		Decisions: dec, Store: store, Locker: locker, Clock: clk,
		Outbox: outboxFunc(func(_ context.Context, ev stateful.ConditionEvent) error {
			scanEvs = append(scanEvs, ev)
			return nil
		}),
	})
	must(t, err)
	must(t, obsEng.RegisterRule(stateful.RuleSpec{ID: "r1-for", DecisionName: "col.check", For: 2 * time.Second}))
	clk.Advance(3 * time.Second)
	for _, sc := range []struct {
		name string
		ctx  context.Context
	}{{"org-a", orgA}, {"org-b", orgB}} {
		scanEvs = nil
		n, err := obsEng.ScanDue(sc.ctx, 10)
		must(t, err)
		if n != 1 {
			t.Fatalf("%s ScanDue = %d, want 1", sc.name, n)
		}
		recordIdem(sc.name+"/scandue", scanEvs)
	}

	// 2. Colon/escape collisions: SubjectKey "grp:west" vs GroupKey "west", "x:y" vs "x%3Ay", and scope ID "a:b"+"c" vs "a"+"b:c".
	rSubjGrp, err := eng.Ingest(orgA, stateful.Observation{RuleID: "r1", SubjectKey: "grp:west", Input: json.RawMessage(`{"match":true}`)})
	must(t, err)
	recordIdem("subj=grp:west", rSubjGrp.EventsEmitted)

	rColon, err := eng.Ingest(orgA, stateful.Observation{RuleID: "r1", SubjectKey: "x:y", Input: json.RawMessage(`{"match":true}`)})
	must(t, err)
	recordIdem("subj=x:y", rColon.EventsEmitted)

	rEsc, err := eng.Ingest(orgA, stateful.Observation{RuleID: "r1", SubjectKey: "x%3Ay", Input: json.RawMessage(`{"match":true}`)})
	must(t, err)
	recordIdem("subj=x%3Ay", rEsc.EventsEmitted)

	rSplit1, err := eng.Ingest(bindCustomScope(t, "t-1", "org", "a:b"), stateful.Observation{RuleID: "r1", SubjectKey: "c", Input: json.RawMessage(`{"match":true}`)})
	must(t, err)
	recordIdem("scope=a:b/subj=c", rSplit1.EventsEmitted)

	rSplit2, err := eng.Ingest(bindCustomScope(t, "t-1", "org", "a"), stateful.Observation{RuleID: "r1", SubjectKey: "b:c", Input: json.RawMessage(`{"match":true}`)})
	must(t, err)
	recordIdem("scope=a/subj=b:c", rSplit2.EventsEmitted)

	// Verify lock keys acquired for distinct scope/subject pairs are distinct (exclude ScanDue re-locking r1-for).
	lockPair := func(label string, fn func()) string {
		t.Helper()
		locker.mu.Lock()
		before := len(locker.acquired)
		locker.mu.Unlock()
		fn()
		locker.mu.Lock()
		defer locker.mu.Unlock()
		if len(locker.acquired) <= before {
			t.Fatalf("%s acquired no lock", label)
		}
		return locker.acquired[before]
	}
	l1 := lockPair("org-a/r1", func() {
		_, err := eng.Ingest(orgA, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"match":false}`)})
		must(t, err)
	})
	l2 := lockPair("org-b/r1", func() {
		_, err := eng.Ingest(orgB, stateful.Observation{RuleID: "r1", SubjectKey: "s1", Input: json.RawMessage(`{"match":false}`)})
		must(t, err)
	})
	l3 := lockPair("subj=x:y", func() {
		_, err := eng.Ingest(orgA, stateful.Observation{RuleID: "r1", SubjectKey: "x:y", Input: json.RawMessage(`{"match":false}`)})
		must(t, err)
	})
	l4 := lockPair("subj=x%3Ay", func() {
		_, err := eng.Ingest(orgA, stateful.Observation{RuleID: "r1", SubjectKey: "x%3Ay", Input: json.RawMessage(`{"match":false}`)})
		must(t, err)
	})
	l5 := lockPair("scope=a:b/subj=c", func() {
		_, err := eng.Ingest(bindCustomScope(t, "t-1", "org", "a:b"), stateful.Observation{RuleID: "r1", SubjectKey: "c", Input: json.RawMessage(`{"match":false}`)})
		must(t, err)
	})
	l6 := lockPair("scope=a/subj=b:c", func() {
		_, err := eng.Ingest(bindCustomScope(t, "t-1", "org", "a"), stateful.Observation{RuleID: "r1", SubjectKey: "b:c", Input: json.RawMessage(`{"match":false}`)})
		must(t, err)
	})
	seenLock := map[string]string{}
	for label, key := range map[string]string{
		"org-a/r1": l1, "org-b/r1": l2, "subj=x:y": l3, "subj=x%3Ay": l4,
		"scope=a:b/subj=c": l5, "scope=a/subj=b:c": l6,
	} {
		if prev, dup := seenLock[key]; dup {
			t.Errorf("lock key collision %q between %s and %s", key, prev, label)
		}
		seenLock[key] = label
	}
}

type outboxFunc func(context.Context, stateful.ConditionEvent) error

func (f outboxFunc) EmitConditionEvent(ctx context.Context, ev stateful.ConditionEvent) error {
	return f(ctx, ev)
}
