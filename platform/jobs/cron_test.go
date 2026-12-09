package jobs_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestCronParserAndDST(t *testing.T) {
	// Basic 5-field + steps + ranges + Sunday=7.
	sched, err := jobs.ParseCron("*/15 9-17 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	// Friday 2026-12-04 16:50 UTC -> 17:00 UTC.
	got := sched.Next(time.Date(2026, 12, 4, 16, 50, 0, 0, time.UTC), time.UTC)
	want := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	// Friday 17:45 -> skips Sat/Sun -> Monday 2026-12-07 09:00 UTC.
	got2 := sched.Next(time.Date(2026, 12, 4, 17, 45, 0, 0, time.UTC), time.UTC)
	want2 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	if !got2.Equal(want2) {
		t.Fatalf("expected Monday %v, got %v", want2, got2)
	}

	// DST Spring-Forward gap in America/New_York: 2026-03-08 02:00 jumps to 03:00!
	// A 02:30 daily job skips nonexistent 2026-03-08 02:30 and fires 2026-03-09 02:30 EDT cleanly.
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	dstSched, err := jobs.ParseCron("30 2 * * *")
	if err != nil {
		t.Fatal(err)
	}
	beforeSpring := time.Date(2026, 3, 8, 1, 0, 0, 0, ny)
	nextSpring := dstSched.Next(beforeSpring, ny)
	wantSpring := time.Date(2026, 3, 9, 2, 30, 0, 0, ny)
	if !nextSpring.Equal(wantSpring) {
		t.Fatalf("DST spring-forward expected %v, got %v", wantSpring, nextSpring)
	}

	// DST Fall-Back overlap in America/New_York: 2026-11-01 01:30 occurs twice.
	// Next strictly advances without looping.
	fallSched, _ := jobs.ParseCron("30 1 * * *")
	beforeFall := time.Date(2026, 11, 1, 0, 0, 0, 0, ny)
	firstFall := fallSched.Next(beforeFall, ny)
	if firstFall.Hour() != 1 || firstFall.Minute() != 30 {
		t.Fatalf("DST fall-back first expected 01:30, got %v", firstFall)
	}
	afterFall := fallSched.Next(firstFall, ny)
	if !afterFall.After(firstFall) {
		t.Fatalf("DST fall-back next must be strictly after %v, got %v", firstFall, afterFall)
	}

	// Macros & invalid expressions.
	for _, macro := range []string{"@hourly", "@daily", "@weekly", "@monthly", "@yearly"} {
		if _, err := jobs.ParseCron(macro); err != nil {
			t.Fatalf("macro %s failed: %v", macro, err)
		}
	}
	for _, bad := range []string{"", "* * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *"} {
		if _, err := jobs.ParseCron(bad); !errors.Is(err, jobs.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %q, got %v", bad, err)
		}
	}
}

func TestCronSchedulerMisfireLeaderAndPerTenantIsolation(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cron.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"cron": jobsdb.CronMigrationsFor(dialect.Engine),
	}), 4700005, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "cron", Directory: "cron"}}); err != nil {
		t.Fatal(err)
	}
	cronStore, err := jobsdb.NewCronStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}

	taipei, _ := time.LoadLocation("Asia/Taipei") // UTC+8
	// 2026-12-04 01:00 UTC == 09:00 Asia/Taipei, 01:00 UTC
	now := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)
	locker := lock.NewMemory()

	var dispatched []jobs.Job
	enqueue := func(_ context.Context, j jobs.Job) error {
		if j.Owner.TenantID == "t-broken" {
			return errors.New("simulated tenant queue error")
		}
		dispatched = append(dispatched, j)
		return nil
	}

	sched, err := jobs.NewCronScheduler(locker, cronStore, enqueue,
		jobs.WithCronClock(clock.NewFake(now)),
		jobs.WithCronTenants(
			func(context.Context) ([]string, error) { return []string{"t-taipei", "t-utc", "t-broken"}, nil },
			func(_ context.Context, tid string) (*time.Location, error) {
				if tid == "t-taipei" || tid == "t-broken" {
					return taipei, nil
				}
				return time.UTC, nil
			},
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	// Daily 09:00 in each tenant's local timezone!
	if err := sched.Register(jobs.ScheduledJob{
		Name:          "morning-digest",
		CronExpr:      "0 9 * * *",
		JobType:       "digest.send",
		SchemaVersion: 1,
		PerTenant:     true,
		Misfire:       jobs.MisfireFireOnce,
	}); err != nil {
		t.Fatal(err)
	}

	// Tick 1 at 01:00 UTC (09:00 Taipei): t-taipei fires, t-broken errors isolated, t-utc NOT due yet!
	rep, err := sched.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Leader || rep.Dispatched != 1 || len(rep.Errors) != 1 || rep.Errors[0].TenantID != "t-broken" {
		t.Fatalf("unexpected tick1 report: %+v", rep)
	}
	if len(dispatched) != 1 || dispatched[0].Owner.TenantID != "t-taipei" || dispatched[0].Owner.Kind != "tenant" {
		t.Fatalf("unexpected dispatched jobs: %+v", dispatched)
	}

	// Re-tick at same instant -> idempotent, zero duplicate dispatches!
	rep2, err := sched.Tick(ctx)
	if err != nil || rep2.Dispatched != 0 {
		t.Fatalf("expected zero duplicates on repeat tick, got %+v err=%v", rep2, err)
	}

	// Multi-instance leader lock contention: holding leader lock prevents second scheduler from firing.
	held, err := locker.Acquire(ctx, "pangolin:jobs:cron:leader", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	repStandby, err := sched.Tick(ctx)
	if err != nil || repStandby.Leader {
		t.Fatalf("expected Leader=false while lock held, got %+v err=%v", repStandby, err)
	}
	_ = held.Release(ctx)

	// Misfire policies: FireAll (bounded burst) vs Skip.
	memState := jobs.NewMemoryCronStateStore()
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	_, _ = memState.MarkDispatched(ctx, "burst-job", "host", t0, "seed:1")
	_, _ = memState.MarkDispatched(ctx, "skip-job", "host", t0, "seed:2")
	var burstJobs []jobs.Job
	s2, _ := jobs.NewCronScheduler(lock.NewMemory(), memState, func(_ context.Context, j jobs.Job) error {
		burstJobs = append(burstJobs, j)
		return nil
	}, jobs.WithCronClock(clock.NewFake(t0.Add(5*time.Minute))))
	_ = s2.Register(jobs.ScheduledJob{
		Name: "burst-job", CronExpr: "* * * * *", JobType: "t", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"},
		Misfire:    jobs.MisfireFireAll, MaxMisfireBurst: 3,
	})
	_ = s2.Register(jobs.ScheduledJob{
		Name: "skip-job", CronExpr: "0 10 * * *", JobType: "t", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"},
		Misfire:    jobs.MisfireSkip,
	})
	repBurst, err := s2.Tick(ctx)
	if err != nil || repBurst.Dispatched != 3 || repBurst.Skipped != 2 || len(burstJobs) != 3 {
		t.Fatalf("expected 3 bounded misfire dispatches + 2 skipped, got %+v len=%d err=%v", repBurst, len(burstJobs), err)
	}
}
