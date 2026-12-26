package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failingLocker struct{ err error }

func (f failingLocker) Acquire(context.Context, string, time.Duration) (lock.Lease, error) {
	return nil, f.err
}

type failingCronState struct {
	getErr  error
	markErr error
}

func (f failingCronState) GetLastFired(context.Context, string, string) (time.Time, bool, error) {
	return time.Time{}, false, f.getErr
}
func (f failingCronState) MarkDispatched(context.Context, string, string, time.Time, string) (bool, error) {
	return false, f.markErr
}

func TestCronAndJobsCoverageEdges(t *testing.T) {
	// ErrCapacity interface methods.
	type httpErr interface {
		Code() string
		HTTPStatus() int
	}
	if he, ok := jobs.ErrCapacity.(httpErr); !ok || he.Code() != "JOB_CAPACITY_EXCEEDED" || he.HTTPStatus() != http.StatusTooManyRequests || jobs.ErrCapacity.Error() != "JOB_CAPACITY_EXCEEDED" {
		t.Fatal("ErrCapacity methods mismatch")
	}

	// Cron parser branches: String, 5-7 Sunday range, DOM+DOW OR, DOM-only, step from single start, impossible Feb 31.
	sSun, err := jobs.ParseCron("0 0 * * 5-7")
	if err != nil || sSun.String() != "0 0 * * 5-7" {
		t.Fatalf("5-7 failed: %v %q", err, sSun.String())
	}
	sOr, err := jobs.ParseCron("0 12 15 * 1")
	if err != nil {
		t.Fatal(err)
	}
	if next := sOr.Next(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), nil); next.IsZero() {
		t.Fatal("DOM+DOW OR next should not be zero")
	}
	sDOM, err := jobs.ParseCron("5/20 1,2 10 3 *")
	if err != nil {
		t.Fatal(err)
	}
	if next := sDOM.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC); next.Month() != time.March || next.Day() != 10 {
		t.Fatalf("expected March 10, got %v", next)
	}
	// Impossible date: Feb 31 -> Next returns zero time cleanly!
	sImpossible, err := jobs.ParseCron("0 0 31 2 *")
	if err != nil {
		t.Fatal(err)
	}
	if next := sImpossible.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC); !next.IsZero() {
		t.Fatalf("Feb 31 should return zero time, got %v", next)
	}
	// Invalid syntax branches.
	for _, bad := range []string{
		"1,,2 * * * *", "1/2/3 * * * *", "1-2-3 * * * *", "5-2 * * * *", "abc * * * *",
		"* * * * 5-9", "* * * * a-b",
	} {
		if _, err := jobs.ParseCron(bad); !errors.Is(err, jobs.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %q, got %v", bad, err)
		}
	}

	// NewCronScheduler & Register validation errors.
	if _, err := jobs.NewCronScheduler(nil, nil, nil); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 4, 10, 5, 0, 0, time.UTC)
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), jobs.NewMemoryCronStateStore(), func(context.Context, jobs.Job) error {
		return nil
	}, jobs.WithCronLeaderKey("custom:leader", time.Minute), jobs.WithCronClock(clock.NewFake(now)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{Name: "a", CronExpr: "bad", JobType: "t", SchemaVersion: 1}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{Name: "a", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1, Misfire: "bad"}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{Name: "a", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1, Payload: json.RawMessage(`{bad`)}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{Name: "a", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal("non-PerTenant without FixedOwner should fail")
	}
	// Duplicate registration fails.
	validJob := jobs.ScheduledJob{
		Name: "ok", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "h", Kind: "tenant", ID: "h"},
		Misfire:    jobs.MisfireSkip,
	}
	if err := sched.Register(validJob); err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(validJob); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal("duplicate schedule should fail")
	}
	// MisfireSkip fires when within current minute.
	if rep, err := sched.Tick(context.Background()); err != nil || rep.Dispatched != 1 {
		t.Fatalf("MisfireSkip current minute: %+v %v", rep, err)
	}
	if _, err := sched.Tick(nil); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}

	// Locker error, missing TenantEnumerator, tenant enumerator error, timezone error, and CronStateStore errors.
	boom := errors.New("boom")
	sLockErr, _ := jobs.NewCronScheduler(failingLocker{err: boom}, jobs.NewMemoryCronStateStore(), func(context.Context, jobs.Job) error { return nil })
	if _, err := sLockErr.Tick(context.Background()); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	sNoEnum, _ := jobs.NewCronScheduler(lock.NewMemory(), jobs.NewMemoryCronStateStore(), func(context.Context, jobs.Job) error { return nil })
	_ = sNoEnum.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1, PerTenant: true})
	if rep, err := sNoEnum.Tick(context.Background()); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("expected error without TenantEnumerator: %+v %v", rep, err)
	}
	sEnumErr, _ := jobs.NewCronScheduler(lock.NewMemory(), jobs.NewMemoryCronStateStore(), func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronTenants(func(context.Context) ([]string, error) { return nil, boom }, nil))
	_ = sEnumErr.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1, PerTenant: true})
	if rep, err := sEnumErr.Tick(context.Background()); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("expected enumerator error: %+v %v", rep, err)
	}
	sTZErr, _ := jobs.NewCronScheduler(lock.NewMemory(), jobs.NewMemoryCronStateStore(), func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronTenants(
			func(context.Context) ([]string, error) { return []string{"t1"}, nil },
			func(context.Context, string) (*time.Location, error) { return nil, boom },
		))
	_ = sTZErr.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1, PerTenant: true})
	if rep, err := sTZErr.Tick(context.Background()); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("expected tz error: %+v %v", rep, err)
	}
	sStateGetErr, _ := jobs.NewCronScheduler(lock.NewMemory(), failingCronState{getErr: boom}, func(context.Context, jobs.Job) error { return nil })
	_ = sStateGetErr.Register(validJob)
	if rep, err := sStateGetErr.Tick(context.Background()); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("expected getErr: %+v %v", rep, err)
	}
	sStateMarkErr, _ := jobs.NewCronScheduler(lock.NewMemory(), failingCronState{markErr: boom}, func(context.Context, jobs.Job) error { return nil })
	_ = sStateMarkErr.Register(validJob)
	if rep, err := sStateMarkErr.Tick(context.Background()); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("expected markErr: %+v %v", rep, err)
	}

	// Exercise MemoryCronStateStore duplicate guard & Worker.Start stop lifecycle.
	memSt := jobs.NewMemoryCronStateStore()
	if ok, _ := memSt.MarkDispatched(context.Background(), "s", "t", now, "dup"); !ok {
		t.Fatal("first mark")
	}
	if ok, _ := memSt.MarkDispatched(context.Background(), "s", "t", now, "dup"); ok {
		t.Fatal("dup mark should return false")
	}
	// Cron month rollover (December -> January next year) and minute rollover.
	sDec, _ := jobs.ParseCron("59 23 31 12 *")
	nextDec := sDec.Next(time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), time.UTC)
	if nextDec.Year() != 2027 || nextDec.Month() != time.December {
		t.Fatalf("expected Dec 2027, got %v", nextDec)
	}
	// Worker.Start with immediate cancellation.
	regW, _ := jobs.NewRegistry(1024, jobs.Definition{
		Type: "noop", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	polW := jobs.Policy{
		Lease: 10 * time.Second, ExecutionTimeout: 5 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 5 * time.Millisecond, RetryInitial: time.Second, RetryMax: 5 * time.Second,
		Retention: time.Hour, MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10,
	}
	fakeW := clock.NewSentinelFake()
	claimedCh := make(chan struct{}, 1)
	w, err := jobs.NewWorker(emptyJobStore{claimed: claimedCh}, regW, polW, "w1",
		func(ctx context.Context, _ jobs.Job) (context.Context, error) { return ctx, nil },
		func(context.Context, jobs.Job) error { return nil }, nil, jobs.WithWorkerClock(fakeW))
	if err != nil {
		t.Fatal(err)
	}
	w.Start()
	<-claimedCh
	qCtx, qCancel := context.WithTimeout(context.Background(), time.Second)
	defer qCancel()
	_ = w.Quiesce(qCtx)
	_ = w.Drain(qCtx)
	w.Cancel()
}

type emptyJobStore struct {
	claimed chan struct{}
}

func (s emptyJobStore) Claim(context.Context, string) (*jobs.Claim, error) {
	if s.claimed != nil {
		select {
		case s.claimed <- struct{}{}:
		default:
		}
	}
	return nil, nil
}
func (emptyJobStore) Finish(context.Context, jobs.Claim, bool, time.Duration, string) error {
	return nil
}
func (emptyJobStore) Cancelled(context.Context, jobs.Claim) (bool, error) { return false, nil }
func (emptyJobStore) Release(context.Context, jobs.Claim) error           { return nil }

type stubCronControlState struct {
	*jobs.MemoryCronStateStore
	ctrl       map[string]jobs.CronControlState
	dispatched map[string]bool
	getErr     error
	recErr     error
	consErr    error
	consumed   int
}

func (s *stubCronControlState) GetCronControl(_ context.Context, name string) (jobs.CronControlState, bool, error) {
	if s.getErr != nil {
		return jobs.CronControlState{}, false, s.getErr
	}
	c, ok := s.ctrl[name]
	return c, ok, nil
}

func (s *stubCronControlState) RecordManualDispatch(_ context.Context, _, _ string, _ time.Time, key string) (bool, error) {
	if s.recErr != nil {
		return false, s.recErr
	}
	if s.dispatched[key] {
		return false, nil
	}
	s.dispatched[key] = true
	return true, nil
}

func (s *stubCronControlState) ConsumeManualTrigger(_ context.Context, name string, _ time.Time) (bool, error) {
	if s.consErr != nil {
		return false, s.consErr
	}
	s.consumed++
	c := s.ctrl[name]
	c.ManualTriggerAt = nil
	s.ctrl[name] = c
	return true, nil
}

type uniqueErr struct{}

func (uniqueErr) Error() string      { return "UNIQUE constraint failed" }
func (uniqueErr) UniqueViolation() bool { return true }

func TestCronSchedulerControlPauseAndManualTrigger(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	newCtrl := func() *stubCronControlState {
		return &stubCronControlState{
			MemoryCronStateStore: jobs.NewMemoryCronStateStore(),
			ctrl:                 map[string]jobs.CronControlState{},
			dispatched:           map[string]bool{},
		}
	}

	// 1. Paused skips recurring; manual trigger fires once and is consumed.
	st := newCtrl()
	trig := now
	st.ctrl["paused"] = jobs.CronControlState{Paused: true}
	st.ctrl["manual"] = jobs.CronControlState{ManualTriggerAt: &trig}
	fired := map[string]int{}
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), st, func(_ context.Context, j jobs.Job) error {
		fired[j.Type]++
		return nil
	}, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	for name, expr := range map[string]string{"paused": "* * * * *", "manual": "0 3 * * *"} {
		if err := sched.Register(jobs.ScheduledJob{
			Name: name, CronExpr: expr, JobType: name, SchemaVersion: 1,
			FixedOwner: owner, Misfire: jobs.MisfireSkip,
		}); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := sched.Tick(ctx)
	if err != nil || len(rep.Errors) != 0 || rep.Dispatched != 1 || rep.Skipped != 1 || fired["paused"] != 0 || fired["manual"] != 1 || st.consumed != 1 {
		t.Fatalf("first Tick = (%+v, %v) fired=%+v consumed=%d", rep, err, fired, st.consumed)
	}
	// Duplicate unique error during manual trigger is tolerated and consumed cleanly.
	trig2 := now.Add(time.Second)
	st.ctrl["manual"] = jobs.CronControlState{ManualTriggerAt: &trig2}
	dupSched, err := jobs.NewCronScheduler(lock.NewMemory(), st, func(context.Context, jobs.Job) error {
		return uniqueErr{}
	}, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := dupSched.Register(jobs.ScheduledJob{
		Name: "manual", CronExpr: "0 3 * * *", JobType: "manual", SchemaVersion: 1,
		FixedOwner: owner, Misfire: jobs.MisfireSkip,
	}); err != nil {
		t.Fatal(err)
	}
	if rep, err := dupSched.Tick(ctx); err != nil || len(rep.Errors) != 0 || rep.Dispatched != 0 {
		t.Fatalf("unique violation manual Tick = (%+v, %v)", rep, err)
	}

	// 2. Error branches: GetCronControl, PerTenant nil/enum err, enqueue err, RecordManualDispatch err, ConsumeManualTrigger err.
	st.getErr = errors.New("ctrl down")
	if rep, err := sched.Tick(ctx); err != nil || len(rep.Errors) != 2 {
		t.Fatalf("getErr Tick = (%+v, %v), want 2 errors", rep, err)
	}
	st.getErr = nil

	ptState := newCtrl()
	ptState.ctrl["pt"] = jobs.CronControlState{ManualTriggerAt: &trig}
	ptNil, err := jobs.NewCronScheduler(lock.NewMemory(), ptState, func(context.Context, jobs.Job) error { return nil }, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := ptNil.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := ptNil.Tick(ctx); err != nil || len(rep.Errors) == 0 {
		t.Fatalf("PerTenant nil tenants manual Tick = (%+v, %v)", rep, err)
	}
	ptEnumErr, err := jobs.NewCronScheduler(lock.NewMemory(), ptState, func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronClock(clk),
		jobs.WithCronTenants(func(context.Context) ([]string, error) { return nil, errors.New("enum fail") }, nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := ptEnumErr.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := ptEnumErr.Tick(ctx); err != nil || len(rep.Errors) == 0 {
		t.Fatalf("PerTenant enum err manual Tick = (%+v, %v)", rep, err)
	}
	ptOK, err := jobs.NewCronScheduler(lock.NewMemory(), ptState, func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronClock(clk),
		jobs.WithCronTenants(func(context.Context) ([]string, error) { return []string{"t1", "t2"}, nil }, nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := ptOK.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := ptOK.Tick(ctx); err != nil || len(rep.Errors) != 0 || rep.Dispatched != 2 {
		t.Fatalf("PerTenant manual Tick = (%+v, %v), want 2 dispatched", rep, err)
	}

	errEnqState := newCtrl()
	errEnqState.ctrl["m"] = jobs.CronControlState{ManualTriggerAt: &trig}
	errEnqSched, err := jobs.NewCronScheduler(lock.NewMemory(), errEnqState, func(context.Context, jobs.Job) error { return errors.New("enq boom") }, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := errEnqSched.Register(jobs.ScheduledJob{Name: "m", CronExpr: "0 3 * * *", JobType: "m", SchemaVersion: 1, FixedOwner: owner, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := errEnqSched.Tick(ctx); err != nil || len(rep.Errors) != 1 || errEnqState.ctrl["m"].ManualTriggerAt == nil {
		t.Fatalf("enqueue err must keep ManualTriggerAt: (%+v, %v)", rep, err)
	}

	recErrState := newCtrl()
	recErrState.ctrl["m"] = jobs.CronControlState{ManualTriggerAt: &trig}
	recErrState.recErr = errors.New("rec boom")
	recErrSched, err := jobs.NewCronScheduler(lock.NewMemory(), recErrState, func(context.Context, jobs.Job) error { return nil }, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := recErrSched.Register(jobs.ScheduledJob{Name: "m", CronExpr: "0 3 * * *", JobType: "m", SchemaVersion: 1, FixedOwner: owner, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := recErrSched.Tick(ctx); err != nil || len(rep.Errors) != 1 || recErrState.ctrl["m"].ManualTriggerAt == nil {
		t.Fatalf("recErr must keep ManualTriggerAt: (%+v, %v)", rep, err)
	}

	consErrState := newCtrl()
	consErrState.ctrl["m"] = jobs.CronControlState{ManualTriggerAt: &trig}
	consErrState.consErr = errors.New("cons boom")
	consErrSched, err := jobs.NewCronScheduler(lock.NewMemory(), consErrState, func(context.Context, jobs.Job) error { return nil }, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := consErrSched.Register(jobs.ScheduledJob{Name: "m", CronExpr: "0 3 * * *", JobType: "m", SchemaVersion: 1, FixedOwner: owner, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := consErrSched.Tick(ctx); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("consErr expected 1 error: (%+v, %v)", rep, err)
	}
}

type stubScopedCronControlState struct {
	*stubCronControlState
	ownerPaused map[string]bool
	pending     map[string][]jobs.PendingManualTrigger
	pauseErr    error
	listErr     error
	consByIDErr error
	consumedIDs []string
}

func (s *stubScopedCronControlState) IsOwnerPaused(_ context.Context, name string, owner scope.ScopeRef) (bool, error) {
	if s.pauseErr != nil {
		return false, s.pauseErr
	}
	return s.ownerPaused[name+"|"+owner.TenantID+"|"+owner.Kind+"|"+owner.ID], nil
}

func (s *stubScopedCronControlState) ListPendingManualTriggers(_ context.Context, name string) ([]jobs.PendingManualTrigger, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return append([]jobs.PendingManualTrigger(nil), s.pending[name]...), nil
}

func (s *stubScopedCronControlState) ConsumeManualTriggerByID(_ context.Context, id string, _ time.Time) (bool, error) {
	if s.consByIDErr != nil {
		return false, s.consByIDErr
	}
	s.consumedIDs = append(s.consumedIDs, id)
	for name, list := range s.pending {
		filtered := list[:0]
		for _, trig := range list {
			if trig.ID != id {
				filtered = append(filtered, trig)
			}
		}
		s.pending[name] = filtered
	}
	return true, nil
}

func TestCronSchedulerScopedControlStore(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)
	clk := clock.NewFake(now)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}

	newScoped := func() *stubScopedCronControlState {
		return &stubScopedCronControlState{
			stubCronControlState: &stubCronControlState{
				MemoryCronStateStore: jobs.NewMemoryCronStateStore(),
				ctrl:                 map[string]jobs.CronControlState{},
				dispatched:           map[string]bool{},
			},
			ownerPaused: map[string]bool{},
			pending:     map[string][]jobs.PendingManualTrigger{},
		}
	}

	// Fixed-owner mismatch & PerTenant missing owner are consumed without enqueueing.
	st := newScoped()
	st.pending["fixed"] = []jobs.PendingManualTrigger{
		{ID: "tr-wrong", Schedule: "fixed", IsGlobal: false, Owner: t2, RequestedAt: now},
		{ID: "tr-ok", Schedule: "fixed", IsGlobal: false, Owner: t1, RequestedAt: now},
		{ID: "tr-global", Schedule: "fixed", IsGlobal: true, RequestedAt: now},
	}
	st.pending["pt"] = []jobs.PendingManualTrigger{
		{ID: "pt-ghost", Schedule: "pt", IsGlobal: false, Owner: scope.ScopeRef{TenantID: "ghost", Kind: "tenant", ID: "ghost"}, RequestedAt: now},
	}
	st.ownerPaused["fixed|t1|tenant|t1"] = true
	var fired []string
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), st, func(_ context.Context, j jobs.Job) error {
		fired = append(fired, j.Type+":"+j.Owner.TenantID)
		return nil
	}, jobs.WithCronClock(clk), jobs.WithCronTenants(func(context.Context) ([]string, error) {
		return []string{"t1", "t2"}, nil
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{Name: "fixed", CronExpr: "* * * * *", JobType: "fixed", SchemaVersion: 1, FixedOwner: t1, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	rep, err := sched.Tick(ctx)
	if err != nil || len(rep.Errors) != 2 || len(fired) != 2 || len(st.consumedIDs) != 3 || rep.Skipped != 1 {
		t.Fatalf("scoped Tick = (%+v, %v) fired=%v consumed=%v", rep, err, fired, st.consumedIDs)
	}
	if !errors.Is(rep.Errors[0].Err, scope.ErrDenied) || !errors.Is(rep.Errors[1].Err, jobs.ErrInvalid) {
		t.Fatalf("unexpected scoped tick errors: %+v", rep.Errors)
	}
	if len(st.pending["pt"]) != 1 || st.pending["pt"][0].ID != "pt-ghost" {
		t.Fatalf("inactive PerTenant trigger must remain pending, got %+v", st.pending["pt"])
	}
	// Clear pt-ghost before subsequent error-injection checks.
	st.pending["pt"] = nil
	// Verify defense-in-depth fallback when legacy manual_trigger_at exists without queue rows.
	legacyAt := now
	st.ctrl["fixed"] = jobs.CronControlState{ManualTriggerAt: &legacyAt}
	st.ownerPaused["fixed|t1|tenant|t1"] = false
	if repLegacy, lErr := sched.Tick(ctx); lErr != nil || len(repLegacy.Errors) != 0 || repLegacy.Dispatched != 2 {
		t.Fatalf("legacy fallback Tick = (%+v, %v), want 1 legacy manual + 1 recurring", repLegacy, lErr)
	}
	st.ctrl["fixed"] = jobs.CronControlState{}
	st.ownerPaused["fixed|t1|tenant|t1"] = true

	// Error paths: ListPendingManualTriggers, IsOwnerPaused (fixed + PerTenant), ConsumeManualTriggerByID,
	// enqueue error, RecordManualDispatch error, PerTenant nil/enum error on manual triggers.
	st.listErr = errors.New("list boom")
	if rep, err := sched.Tick(ctx); err != nil || len(rep.Errors) != 2 {
		t.Fatalf("listErr Tick = (%+v, %v)", rep, err)
	}
	st.listErr = nil
	st.pauseErr = errors.New("pause boom")
	if rep, err := sched.Tick(ctx); err != nil || len(rep.Errors) != 3 {
		t.Fatalf("pauseErr Tick = (%+v, %v)", rep, err)
	}
	st.pauseErr = nil
	st.ownerPaused["fixed|t1|tenant|t1"] = false

	st.pending["fixed"] = []jobs.PendingManualTrigger{{ID: "tr-cons", Schedule: "fixed", IsGlobal: false, Owner: t1, RequestedAt: now}}
	st.consByIDErr = errors.New("consume boom")
	if rep, err := sched.Tick(ctx); err != nil || len(rep.Errors) != 1 {
		t.Fatalf("consByIDErr Tick = (%+v, %v)", rep, err)
	}
	st.consByIDErr = nil

	// Enqueue & RecordManualDispatch errors keep trigger pending.
	stErr := newScoped()
	stErr.pending["m"] = []jobs.PendingManualTrigger{{ID: "tr-enq", Schedule: "m", IsGlobal: true, RequestedAt: now}}
	sEnqErr, err := jobs.NewCronScheduler(lock.NewMemory(), stErr, func(context.Context, jobs.Job) error {
		return errors.New("enq boom")
	}, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := sEnqErr.Register(jobs.ScheduledJob{Name: "m", CronExpr: "0 3 * * *", JobType: "m", SchemaVersion: 1, FixedOwner: t1, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := sEnqErr.Tick(ctx); err != nil || len(rep.Errors) != 1 || len(stErr.pending["m"]) != 1 {
		t.Fatalf("enq error must keep pending trigger: (%+v, %v)", rep, err)
	}

	stErr.recErr = errors.New("rec boom")
	sRecErr, err := jobs.NewCronScheduler(lock.NewMemory(), stErr, func(context.Context, jobs.Job) error {
		return nil
	}, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := sRecErr.Register(jobs.ScheduledJob{Name: "m", CronExpr: "0 3 * * *", JobType: "m", SchemaVersion: 1, FixedOwner: t1, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := sRecErr.Tick(ctx); err != nil || len(rep.Errors) != 1 || len(stErr.pending["m"]) != 1 {
		t.Fatalf("rec error must keep pending trigger: (%+v, %v)", rep, err)
	}

	// Unique violation on enqueue tolerated and consumed cleanly.
	stDup := newScoped()
	stDup.pending["m"] = []jobs.PendingManualTrigger{{ID: "tr-dup", Schedule: "m", IsGlobal: false, Owner: t1, RequestedAt: now}}
	sDup, err := jobs.NewCronScheduler(lock.NewMemory(), stDup, func(context.Context, jobs.Job) error {
		return uniqueErr{}
	}, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := sDup.Register(jobs.ScheduledJob{Name: "m", CronExpr: "0 3 * * *", JobType: "m", SchemaVersion: 1, FixedOwner: t1, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := sDup.Tick(ctx); err != nil || len(rep.Errors) != 0 || rep.Dispatched != 0 || len(stDup.pending["m"]) != 0 {
		t.Fatalf("unique violation trigger Tick = (%+v, %v)", rep, err)
	}

	// PerTenant missing tenants & tenant enumerator error on manual triggers.
	stPT := newScoped()
	stPT.pending["pt"] = []jobs.PendingManualTrigger{
		{ID: "pt-g", Schedule: "pt", IsGlobal: true, RequestedAt: now},
		{ID: "pt-o", Schedule: "pt", IsGlobal: false, Owner: t1, RequestedAt: now},
	}
	sPTNil, err := jobs.NewCronScheduler(lock.NewMemory(), stPT, func(context.Context, jobs.Job) error { return nil }, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := sPTNil.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := sPTNil.Tick(ctx); err != nil || len(rep.Errors) < 2 {
		t.Fatalf("PerTenant nil tenants Tick = (%+v, %v)", rep, err)
	}
	sPTEnumErr, err := jobs.NewCronScheduler(lock.NewMemory(), stPT, func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronClock(clk),
		jobs.WithCronTenants(func(context.Context) ([]string, error) { return nil, errors.New("enum boom") }, nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := sPTEnumErr.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	if rep, err := sPTEnumErr.Tick(ctx); err != nil || len(rep.Errors) < 2 {
		t.Fatalf("PerTenant enum error Tick = (%+v, %v)", rep, err)
	}

	// Pending owner manual trigger for an inactive tenant must NOT starve a legacy global manual_trigger_at.
	stNoStarve := newScoped()
	legacyTS := now.Add(-time.Minute)
	stNoStarve.ctrl["pt"] = jobs.CronControlState{ManualTriggerAt: &legacyTS}
	stNoStarve.pending["pt"] = []jobs.PendingManualTrigger{
		{ID: "pt-inactive", Schedule: "pt", IsGlobal: false, Owner: scope.ScopeRef{TenantID: "inactive", Kind: "tenant", ID: "inactive"}, RequestedAt: now},
	}
	var legacyFired []string
	sNoStarve, err := jobs.NewCronScheduler(lock.NewMemory(), stNoStarve, func(_ context.Context, j jobs.Job) error {
		legacyFired = append(legacyFired, j.Owner.TenantID)
		return nil
	}, jobs.WithCronClock(clk), jobs.WithCronTenants(func(context.Context) ([]string, error) {
		return []string{"t1"}, nil
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := sNoStarve.Register(jobs.ScheduledJob{Name: "pt", CronExpr: "0 3 * * *", JobType: "pt", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip}); err != nil {
		t.Fatal(err)
	}
	repNoStarve, err := sNoStarve.Tick(ctx)
	if err != nil || repNoStarve.Dispatched != 1 || len(legacyFired) != 1 || legacyFired[0] != "t1" {
		t.Fatalf("owner trigger starved legacy fallback: rep=%+v err=%v fired=%v", repNoStarve, err, legacyFired)
	}
	if stNoStarve.ctrl["pt"].ManualTriggerAt != nil {
		t.Fatalf("legacy ManualTriggerAt should be consumed, got %v", stNoStarve.ctrl["pt"].ManualTriggerAt)
	}
}
