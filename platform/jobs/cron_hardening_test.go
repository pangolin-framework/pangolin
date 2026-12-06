package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestCronParserOverflowSevenRangesAndLongDispatchKey(t *testing.T) {
	// H6: Reject step > maxVal - minVal + 1 and extreme integer overflow steps.
	for _, bad := range []string{
		"*/61 * * * *",
		"* */25 * * *",
		"* * */32 * *",
		"* * * */13 *",
		"* * * * */8",
		"*/999999999999999999999 * * * *",
		"0/61 * * * *",
		"0 0 * * 7-3",
		"+1 * * * *",
		"*/+2 * * * *",
	} {
		if _, err := jobs.ParseCron(bad); !errors.Is(err, jobs.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %q, got %v", bad, err)
		}
	}

	// H6: 7-7 MUST match ONLY Sunday (not all 7 days of the week!).
	sunOnly, err := jobs.ParseCron("0 9 * * 7-7")
	if err != nil {
		t.Fatalf("7-7 should parse cleanly: %v", err)
	}
	// 2026-12-07 is Monday -> next match must be Sunday 2026-12-13!
	mon := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	gotSun := sunOnly.Next(mon, time.UTC)
	if gotSun.Weekday() != time.Sunday || gotSun.Day() != 13 {
		t.Fatalf("7-7 matched non-Sunday: got %v (%s)", gotSun, gotSun.Weekday())
	}

	// H6: 7/2 matches Sunday cleanly without zero-mask error.
	sunStep, err := jobs.ParseCron("0 9 * * 7/2")
	if err != nil {
		t.Fatalf("7/2 should parse cleanly: %v", err)
	}
	gotSunStep := sunStep.Next(mon, time.UTC)
	if gotSunStep.Weekday() != time.Sunday || gotSunStep.Day() != 13 {
		t.Fatalf("7/2 expected Sunday Dec 13, got %v", gotSunStep)
	}

	// H6: Long schedule name + tenant ID produces deterministic job.ID <= 160 bytes that passes Registry.Validate.
	longName := strings.Repeat("schedule-name-", 10) // 140 bytes
	longTenant := strings.Repeat("tenant-", 12)      // 84 bytes
	reg, err := jobs.NewRegistry(4096, jobs.Definition{
		Type:     "digest.run",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var gotJobs []jobs.Job
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), jobs.NewMemoryCronStateStore(), func(_ context.Context, j jobs.Job) error {
		if err := reg.Validate(j); err != nil {
			return err
		}
		gotJobs = append(gotJobs, j)
		return nil
	}, jobs.WithCronClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{
		Name: longName, CronExpr: "0 10 * * *", JobType: "digest.run", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: longTenant, Kind: "tenant", ID: longTenant},
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := sched.Tick(context.Background())
	if err != nil || rep.Dispatched != 1 || len(rep.Errors) != 0 || len(gotJobs) != 1 {
		t.Fatalf("long dispatchKey tick failed: rep=%+v jobs=%d err=%v", rep, len(gotJobs), err)
	}
	if len(gotJobs[0].ID) > 160 {
		t.Fatalf("job.ID exceeded 160 bytes: len=%d id=%q", len(gotJobs[0].ID), gotJobs[0].ID)
	}
}

func TestCronFeb29CenturyAndDSTFallBackSecondHour(t *testing.T) {
	// M7: Feb 29 across non-leap century year 2100 (2096 -> 2104, 8 years).
	leapSched, err := jobs.ParseCron("0 0 29 2 *")
	if err != nil {
		t.Fatal(err)
	}
	after2096 := time.Date(2096, 2, 29, 0, 0, 0, 0, time.UTC)
	nextLeap := leapSched.Next(after2096, time.UTC)
	wantLeap := time.Date(2104, 2, 29, 0, 0, 0, 0, time.UTC)
	if !nextLeap.Equal(wantLeap) {
		t.Fatalf("Feb 29 across 2100 expected %v, got %v", wantLeap, nextLeap)
	}

	// M7: DST Fall-Back ambiguous second hour in America/New_York (2026-11-01 01:00..01:59 EST).
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// Case 1: Every-minute schedule at 01:59 EDT (05:59 UTC) -> next is 01:00 EST (06:00 UTC), 1 real minute later!
	everyMin, _ := jobs.ParseCron("* * * * *")
	lastFirstHour := time.Date(2026, 11, 1, 1, 59, 0, 0, ny) // 05:59 UTC
	nextMin := everyMin.Next(lastFirstHour, ny)
	if diff := nextMin.Sub(lastFirstHour); diff != time.Minute {
		t.Fatalf("DST fall-back every-minute skipped hour: after=%v got=%v (diff=%v)", lastFirstHour, nextMin, diff)
	}
	if nextMin.Hour() != 1 || nextMin.Minute() != 0 {
		t.Fatalf("expected 01:00 EST, got %v", nextMin)
	}

	// Case 2: 01:30 daily schedule evaluated from 01:05 EST (second hour, 06:05 UTC) -> fires 01:30 EST (06:30 UTC)!
	halfPastOne, _ := jobs.ParseCron("30 1 * * *")
	inSecondHour := time.Date(2026, 11, 1, 6, 5, 0, 0, time.UTC).In(ny) // 01:05 EST
	gotSecond := halfPastOne.Next(inSecondHour, ny)
	wantSecond := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC).In(ny) // 01:30 EST
	if !gotSecond.Equal(wantSecond) {
		t.Fatalf("DST fall-back second hour expected %v, got %v", wantSecond, gotSecond)
	}
}

func TestCronEnqueueFirstMisfireDeadlineRingBufferAndSkipErrors(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// H4: Transient ErrCapacity on enqueue MUST NOT advance watermark; subsequent tick succeeds!
	state := jobs.NewMemoryCronStateStore()
	_, _ = state.MarkDispatched(ctx, "retry-me", "t1", t0, "seed:0")
	failEnqueue := true
	var enqueued []jobs.Job
	now := t0.Add(time.Minute)
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), state, func(_ context.Context, j jobs.Job) error {
		if failEnqueue {
			return jobs.ErrCapacity
		}
		enqueued = append(enqueued, j)
		return nil
	}, jobs.WithCronClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{
		Name: "retry-me", CronExpr: "* * * * *", JobType: "work", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Misfire:    jobs.MisfireFireOnce,
	}); err != nil {
		t.Fatal(err)
	}
	rep1, err := sched.Tick(ctx)
	if err != nil || rep1.Dispatched != 0 || len(rep1.Errors) != 1 || !errors.Is(rep1.Errors[0].Err, jobs.ErrCapacity) {
		t.Fatalf("expected isolated ErrCapacity error on tick 1: %+v err=%v", rep1, err)
	}
	// Watermark must still be t0!
	lastFired, ok, _ := state.GetLastFired(ctx, "retry-me", "t1")
	if !ok || !lastFired.Equal(t0) {
		t.Fatalf("watermark advanced despite enqueue failure: %v", lastFired)
	}
	// Now capacity recovers -> tick 2 enqueues the job and advances watermark!
	failEnqueue = false
	rep2, err := sched.Tick(ctx)
	if err != nil || rep2.Dispatched != 1 || len(rep2.Errors) != 0 || len(enqueued) != 1 {
		t.Fatalf("expected recovery dispatch on tick 2: %+v enqueued=%d err=%v", rep2, len(enqueued), err)
	}

	// H4: Unique violation on enqueue (prior crash between Enqueue and MarkDispatched) advances watermark cleanly without error!
	stateDup := jobs.NewMemoryCronStateStore()
	_, _ = stateDup.MarkDispatched(ctx, "dup-recover", "t1", t0, "seed:dup")
	schedDup, _ := jobs.NewCronScheduler(lock.NewMemory(), stateDup, func(_ context.Context, _ jobs.Job) error {
		return dbport.ErrUniqueViolation
	}, jobs.WithCronClock(func() time.Time { return t0.Add(time.Minute) }))
	_ = schedDup.Register(jobs.ScheduledJob{
		Name: "dup-recover", CronExpr: "* * * * *", JobType: "work", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
	})
	repDup, err := schedDup.Tick(ctx)
	if err != nil || len(repDup.Errors) != 0 || repDup.Dispatched != 0 {
		t.Fatalf("expected idempotent unique-violation watermark advance, got %+v err=%v", repDup, err)
	}
	if lf, ok, _ := stateDup.GetLastFired(ctx, "dup-recover", "t1"); !ok || !lf.Equal(t0.Add(time.Minute)) {
		t.Fatalf("expected watermark advanced after unique-violation recovery, got %v", lf)
	}

	// H5: >1000 missed occurrences (2500 minutes downtime) with MisfireFireAll(MaxMisfireBurst=3)
	// catches up to the LATEST 3 occurrences AND computes non-expired Deadlines from max(fireAt, now)!
	stateLong := jobs.NewMemoryCronStateStore()
	_, _ = stateLong.MarkDispatched(ctx, "long-outage", "t1", t0, "seed:long")
	outageEnd := t0.Add(2500 * time.Minute)
	var outageJobs []jobs.Job
	schedLong, _ := jobs.NewCronScheduler(lock.NewMemory(), stateLong, func(_ context.Context, j jobs.Job) error {
		outageJobs = append(outageJobs, j)
		return nil
	}, jobs.WithCronClock(func() time.Time { return outageEnd }))
	_ = schedLong.Register(jobs.ScheduledJob{
		Name: "long-outage", CronExpr: "* * * * *", JobType: "work", SchemaVersion: 1,
		FixedOwner:      scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Misfire:         jobs.MisfireFireAll,
		MaxMisfireBurst: 3,
		DeadlineWindow:  5 * time.Minute,
	})
	repLong, err := schedLong.Tick(ctx)
	if err != nil || repLong.Dispatched != 3 || repLong.Skipped != 2497 || len(outageJobs) != 3 {
		t.Fatalf("2500-min outage burst expected 3 dispatched + 2497 skipped, got %+v jobs=%d err=%v", repLong, len(outageJobs), err)
	}
	// Latest 3 occurrences must be outageEnd-2m, outageEnd-1m, outageEnd!
	for i, offset := range []time.Duration{-2 * time.Minute, -time.Minute, 0} {
		wantDue := outageEnd.Add(offset)
		if !outageJobs[i].DueAt.Equal(wantDue) {
			t.Fatalf("outage job[%d].DueAt = %v, want %v", i, outageJobs[i].DueAt, wantDue)
		}
		// Deadline must be computed from max(fireAt, now) == outageEnd -> outageEnd + 5m (NOT already expired!).
		wantDeadline := outageEnd.Add(5 * time.Minute)
		if !outageJobs[i].Deadline.Equal(wantDeadline) {
			t.Fatalf("outage job[%d].Deadline = %v, want %v", i, outageJobs[i].Deadline, wantDeadline)
		}
	}

	// M7: MisfireSkip propagates MarkDispatched errors into rep.Errors!
	markBoom := errors.New("state store down")
	skipState := failingMarkWithLast{last: t0, markErr: markBoom}
	schedSkipErr, _ := jobs.NewCronScheduler(lock.NewMemory(), skipState, func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronClock(func() time.Time { return t0.Add(2 * time.Hour) }))
	_ = schedSkipErr.Register(jobs.ScheduledJob{
		Name: "skip-err", CronExpr: "0 * * * *", JobType: "work", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Misfire:    jobs.MisfireSkip,
	})
	// Pick now = t0 + 2h + 5m so latest due (t0 + 2h) is > 1m old -> MisfireSkip calls MarkDispatched!
	schedSkipErr2, _ := jobs.NewCronScheduler(lock.NewMemory(), skipState, func(context.Context, jobs.Job) error { return nil },
		jobs.WithCronClock(func() time.Time { return t0.Add(2*time.Hour + 5*time.Minute) }))
	_ = schedSkipErr2.Register(jobs.ScheduledJob{
		Name: "skip-err", CronExpr: "0 * * * *", JobType: "work", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Misfire:    jobs.MisfireSkip,
	})
	repSkipErr, err := schedSkipErr2.Tick(ctx)
	if err != nil || len(repSkipErr.Errors) != 1 || !errors.Is(repSkipErr.Errors[0].Err, markBoom) {
		t.Fatalf("expected MarkDispatched error recorded under MisfireSkip, got %+v err=%v", repSkipErr, err)
	}
	_ = schedSkipErr
}

type failingMarkWithLast struct {
	last    time.Time
	markErr error
}

func (f failingMarkWithLast) GetLastFired(context.Context, string, string) (time.Time, bool, error) {
	return f.last, true, nil
}
func (f failingMarkWithLast) MarkDispatched(context.Context, string, string, time.Time, string) (bool, error) {
	return false, f.markErr
}

func FuzzParseCron(f *testing.F) {
	seeds := []string{
		"* * * * *",
		"*/15 9-17 * * 1-5",
		"0 9 * * 7-7",
		"0 9 * * 5-7/2",
		"0 9 * * 7/2",
		"0 9 * * 7-3",
		"*/61 * * * *",
		"*/9999999999999999999 * * * *",
		"0 0 29 2 *",
		"0 0 31 2 *",
		"30 2 * * *",
		"30 1 * * *",
		"@daily",
		"@hourly",
		"",
		"1,,2 * * * *",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	ny, _ := time.LoadLocation("America/New_York")
	probeTimes := []time.Time{
		time.Date(2026, 3, 8, 1, 59, 0, 0, ny),
		time.Date(2026, 11, 1, 1, 59, 0, 0, ny),
		time.Date(2096, 2, 29, 0, 0, 0, 0, time.UTC),
	}
	f.Fuzz(func(t *testing.T, expr string) {
		sched, err := jobs.ParseCron(expr)
		if err != nil {
			return
		}
		for _, pt := range probeTimes {
			next := sched.Next(pt, pt.Location())
			if !next.IsZero() && !next.After(pt) {
				t.Fatalf("Next(%q, %v) returned non-advancing instant %v", expr, pt, next)
			}
		}
	})
}
