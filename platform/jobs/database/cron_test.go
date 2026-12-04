package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteCronStoreCoverage(t *testing.T) {
	if _, err := jobsdb.NewCronStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(jobsdb.CronMigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("CronMigrationsFor(%s): %v %v", eng, entries, err)
		}
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cronstore.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"cron": jobsdb.CronMigrationsFor(d.Engine),
	}), 4700005, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "cron", Directory: "cron"}}); err != nil {
		t.Fatal(err)
	}

	st, _ := jobsdb.NewCronStore(res.Pool(), d)
	if _, _, err := st.GetLastFired(ctx, "", "t1"); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.MarkDispatched(ctx, "", "t1", time.Now(), "k"); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatal(err)
	}
	if _, ok, err := st.GetLastFired(ctx, "s1", "t1"); err != nil || ok {
		t.Fatalf("expected unset last fired: %v %v", ok, err)
	}
	t1 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	if fresh, err := st.MarkDispatched(ctx, "s1", "t1", t1, "k1"); err != nil || !fresh {
		t.Fatalf("MarkDispatched 1: %v %v", fresh, err)
	}
	if fresh, err := st.MarkDispatched(ctx, "s1", "t1", t1, "k1"); err != nil || fresh {
		t.Fatalf("MarkDispatched dup: %v %v", fresh, err)
	}
	// Earlier fireAt does not regress watermark; later advances it.
	_, _ = st.MarkDispatched(ctx, "s1", "t1", t1.Add(-time.Minute), "k0")
	t2 := t1.Add(time.Hour)
	_, _ = st.MarkDispatched(ctx, "s1", "t1", t2, "k2")
	got, ok, err := st.GetLastFired(ctx, "s1", "t1")
	if err != nil || !ok || !got.Equal(t2) {
		t.Fatalf("expected %v, got %v ok=%v err=%v", t2, got, ok, err)
	}

	// MySQL SQL branch exercise.
	mysqlSt, _ := jobsdb.NewCronStore(res.Pool(), dbport.Dialect{Engine: dbport.EngineMySQL})
	_, _ = mysqlSt.MarkDispatched(ctx, "s1", "t1", t2, "k3")

	// Corrupt timestamp in cron_states -> ParseTimestamp error branch.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_jobs_cron_states SET last_fired_at = 'bad-ts' WHERE schedule_name = 's1'")
	if _, _, err := st.GetLastFired(ctx, "s1", "t1"); err == nil {
		t.Fatal("expected ParseTimestamp error")
	}
	// Drop cron_states table -> MarkDispatched upsert error branch.
	_, _ = res.Pool().ExecContext(ctx, "DROP TABLE pangolin_jobs_cron_states")
	if _, err := st.MarkDispatched(ctx, "s1", "t1", t2, "k-drop"); err == nil {
		t.Fatal("expected upsert error when cron_states missing")
	}

	// Closed DB errors.
	_ = res.Pool().Close()
	if _, _, err := st.GetLastFired(ctx, "s1", "t1"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := st.MarkDispatched(ctx, "s1", "t1", t2, "k4"); err == nil {
		t.Fatal("expected error")
	}
}

func TestJobsStoreAdditionalCoverage(t *testing.T) {
	db, mgrUOW, st, b := setupSQLiteJobs(t, "jobs_cov", 10)
	ctx := context.Background()

	reg, _ := jobs.NewRegistry(1024, jobs.Definition{
		Type: "emails.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: 500 * time.Millisecond,
		Retention: time.Second, MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10,
	}
	// Postgres dialect lockClause branch via Claim on postgres-dialect store.
	pgSt, _ := jobsdb.NewStore(db, dbport.Dialect{Engine: dbport.EnginePostgres}, reg, pol, func(context.Context, string) error { return nil })
	_, _ = pgSt.Claim(ctx, "w1")

	denySt, _ := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, pol, func(context.Context, string) error { return scope.ErrDenied })

	ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	actor := scope.PrincipalRef{Kind: "user", ID: "u1"}
	job := jobs.Job{
		ID: "j-unlim", Type: "emails.send", Version: 1, Owner: ref, Actor: actor,
		Payload: json.RawMessage(`{}`), DueAt: time.Now().UTC().Add(-time.Second), Deadline: time.Now().UTC().Add(time.Hour),
	}

	// Enqueue error paths: unbound, authz denied, invalid job, no UOW.
	if err := st.Enqueue(ctx, job); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := denySt.Enqueue(b, job); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	badJob := job
	badJob.Type = "unknown"
	if err := st.Enqueue(b, badJob); err == nil {
		t.Fatal("expected registry validate error")
	}
	if err := st.Enqueue(b, job); err == nil {
		t.Fatal("expected uow.Check error")
	}

	// Enqueue with MaxPending == 0 (unlimited branch) + Claim + Finish + Purge (>0 deleted!).
	if err := mgrUOW.Within(b, uow.Options{Mode: uow.ReadWrite}, func(uCtx context.Context) error {
		return st.Enqueue(uCtx, job)
	}); err != nil {
		t.Fatalf("Enqueue unlimited: %v", err)
	}
	cl, err := st.Claim(ctx, "w1")
	if err != nil || cl == nil {
		t.Fatalf("Claim: %v %v", cl, err)
	}
	if err := st.Finish(ctx, *cl, true, 0, ""); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	// Backdate finished_at so Purge deletes > 0 rows and decrements used_count.
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET finished_at = '2020-01-01T00:00:00Z' WHERE id = 'j-unlim'")
	if n, err := st.Purge(ctx); err != nil || n != 1 {
		t.Fatalf("Purge expected 1, got %d %v", n, err)
	}

	// Claim on a pre-cancelled processing job -> transitions to cancelled without returning a claim.
	job2 := job
	job2.ID = "j-cancel-claim"
	if err := mgrUOW.Within(b, uow.Options{Mode: uow.ReadWrite}, func(uCtx context.Context) error {
		return st.Enqueue(uCtx, job2)
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET cancel_requested = 1 WHERE id = 'j-cancel-claim'")
	if cl2, err := st.Claim(ctx, "w1"); err != nil || cl2 != nil {
		t.Fatalf("expected nil claim for pre-cancelled job, got %v %v", cl2, err)
	}

	// Finish with ErrLeaseLost and Finish with cancel_requested -> ErrCancelled.
	job3 := job
	job3.ID = "j-finish-cancel"
	if err := mgrUOW.Within(b, uow.Options{Mode: uow.ReadWrite}, func(uCtx context.Context) error {
		return st.Enqueue(uCtx, job3)
	}); err != nil {
		t.Fatal(err)
	}
	cl3, err := st.Claim(ctx, "w1")
	if err != nil || cl3 == nil {
		t.Fatalf("Claim j3: %v %v", cl3, err)
	}
	if err := st.Finish(ctx, jobs.Claim{Job: job3, Token: "wrong"}, true, 0, ""); !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost, got %v", err)
	}
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET cancel_requested = 1 WHERE id = 'j-finish-cancel'")
	if err := st.Finish(ctx, *cl3, true, 0, "err"); !errors.Is(err, jobs.ErrCancelled) {
		t.Fatalf("expected ErrCancelled, got %v", err)
	}

	// Finish with corrupt cancel_requested -> ParseBool error branch.
	job4 := job
	job4.ID = "j-bad-bool-finish"
	if err := mgrUOW.Within(b, uow.Options{Mode: uow.ReadWrite}, func(uCtx context.Context) error {
		return st.Enqueue(uCtx, job4)
	}); err != nil {
		t.Fatal(err)
	}
	cl4, _ := st.Claim(ctx, "w1")
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET cancel_requested = 3.14 WHERE id = 'j-bad-bool-finish'")
	if err := st.Finish(ctx, *cl4, true, 0, ""); err == nil {
		t.Fatal("expected ParseBool error on Finish")
	}

	// Claim with corrupt deadline & corrupt cancel_requested -> ParseTimestamp / ParseBool error branches.
	job5 := job
	job5.ID = "j-bad-claim"
	if err := mgrUOW.Within(b, uow.Options{Mode: uow.ReadWrite}, func(uCtx context.Context) error {
		return st.Enqueue(uCtx, job5)
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET deadline = 'bad-ts' WHERE id = 'j-bad-claim'")
	if _, err := st.Claim(ctx, "w1"); err == nil {
		t.Fatal("expected ParseTimestamp error on Claim")
	}
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET deadline = '2099-01-01T00:00:00Z', cancel_requested = 3.14 WHERE id = 'j-bad-claim'")
	if _, err := st.Claim(ctx, "w1"); err == nil {
		t.Fatal("expected ParseBool error on Claim")
	}

	// Purge error branches: missing queue_counters when deleted > 0, then missing jobs table.
	_, _ = db.ExecContext(ctx, "UPDATE pangolin_jobs_jobs SET state = 'succeeded', finished_at = '2020-01-01T00:00:00Z' WHERE id = 'j-bad-claim'")
	_, _ = db.ExecContext(ctx, "DROP TABLE pangolin_jobs_queue_counters")
	if _, err := st.Purge(ctx); err == nil {
		t.Fatal("expected Purge error when queue_counters missing")
	}
	_, _ = db.ExecContext(ctx, "DROP TABLE pangolin_jobs_jobs")
	if _, err := st.Purge(ctx); err == nil {
		t.Fatal("expected Purge error when jobs table missing")
	}

	// Closed DB Purge/Claim/Finish error paths.
	_ = db.Close()
	if _, err := st.Purge(ctx); err == nil {
		t.Fatal("expected Purge error on closed DB")
	}
	if _, err := st.Claim(ctx, "w1"); err == nil {
		t.Fatal("expected Claim error on closed DB")
	}
	if err := st.Finish(ctx, *cl3, true, 0, ""); err == nil {
		t.Fatal("expected Finish error on closed DB")
	}
}
