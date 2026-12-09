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
