package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestJobsMigrationsV051PresentAcrossEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(jobsdb.MigrationsFor(eng), ".")
		expected := []string{"4000001_jobs.sql", "4000002_jobs_capacity.sql", "4800020_jobs_v051.sql"}
		if eng == dbport.EngineMySQL {
			expected = append([]string{"4000000_jobs_scope_compat.sql"}, expected...)
		}
		if eng == dbport.EnginePostgres {
			expected = append(expected, "4920007_jobs_worker_enqueue.sql")
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if err != nil || !slices.Equal(names, expected) {
			t.Fatalf("MigrationsFor(%s): entries=%v err=%v", eng, entries, err)
		}
		cronEntries, err := fs.ReadDir(jobsdb.CronMigrationsFor(eng), ".")
		names = nil
		for _, entry := range cronEntries {
			names = append(names, entry.Name())
		}
		if err != nil || !slices.Equal(names, []string{"4700005_jobs_cron.sql", "4800021_jobs_cron_v051.sql", "4960012_jobs_cron_control.sql", "4960013_jobs_cron_owner_controls.sql", "4960016_jobs_cron_backfill.sql"}) {
			t.Fatalf("CronMigrationsFor(%s): entries=%v err=%v", eng, cronEntries, err)
		}
	}
	mysql4960016, err := fs.ReadFile(jobsdb.CronMigrationsFor(dbport.EngineMySQL), "4960016_jobs_cron_backfill.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mysql4960016), "id VARCHAR(191) COLLATE utf8mb4_bin NOT NULL") {
		t.Fatalf("MySQL 4960016 must widen cron_manual_triggers.id to VARCHAR(191):\n%s", mysql4960016)
	}
}

func TestJobsFinishCancelRaceIdempotentRecancelAndSQLiteConcurrency(t *testing.T) {
	ctx := context.Background()

	// H7: Barrier concurrency test racing Cancel() vs Finish(success=true).
	// Every iteration MUST end in either (state='cancelled' AND Finish returns ErrCancelled)
	// OR (state='succeeded' AND Cancel returns ErrInvalid); never a silent cancellation loss!
	db, mgr, store, authCtx := setupSQLiteJobs(t, "jobs_h7_race", 50)
	for i := range 12 {
		id := fmt.Sprintf("race-cancel-%d", i)
		j := makeJob(id, time.Now().UTC().Add(time.Hour))
		if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			return store.Enqueue(uCtx, j)
		}); err != nil {
			t.Fatal(err)
		}
		cl, err := store.Claim(ctx, "w-race")
		if err != nil || cl == nil {
			t.Fatalf("Claim %s: %+v %v", id, cl, err)
		}
		start := make(chan struct{})
		var cancelErr, finishErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			cancelErr = mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				return store.Cancel(uCtx, cl.Job.ID, "tr-race")
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			finishErr = store.Finish(ctx, *cl, true, 0, "")
		}()
		close(start)
		wg.Wait()

		var finalState string
		if err := db.QueryRowContext(ctx, "SELECT state FROM pangolin_jobs_jobs WHERE id = ?", cl.Job.ID).Scan(&finalState); err != nil {
			t.Fatal(err)
		}
		switch finalState {
		case "cancelled":
			if !errors.Is(finishErr, jobs.ErrCancelled) {
				t.Fatalf("iter %d: finalState=cancelled but Finish returned %v (cancelErr=%v)", i, finishErr, cancelErr)
			}
		case "succeeded":
			if cancelErr == nil {
				t.Fatalf("iter %d: Cancel succeeded yet finalState=succeeded (Finish lost cancellation!)", i)
			}
		default:
			t.Fatalf("iter %d: unexpected finalState %q", i, finalState)
		}
	}

	// M6: Idempotent re-cancel of an already cancel_requested=true processing job succeeds consistently.
	jRecancel := makeJob("job-recancel", time.Now().UTC().Add(time.Hour))
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return store.Enqueue(uCtx, jRecancel)
	}); err != nil {
		t.Fatal(err)
	}
	clRecancel, err := store.Claim(ctx, "w-recancel")
	if err != nil || clRecancel == nil {
		t.Fatalf("Claim recancel: %v %v", clRecancel, err)
	}
	for attempt := range 2 {
		if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			return store.Cancel(uCtx, jRecancel.ID, fmt.Sprintf("tr-recancel-%d", attempt))
		}); err != nil {
			t.Fatalf("Cancel attempt %d failed: %v", attempt, err)
		}
	}
	if err := store.Finish(ctx, *clRecancel, true, 0, ""); !errors.Is(err, jobs.ErrCancelled) {
		t.Fatalf("expected ErrCancelled after idempotent re-cancel, got %v", err)
	}
	// Cancel on already-cancelled job must still fail with ErrInvalid.
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return store.Cancel(uCtx, jRecancel.ID, "tr-after-cancelled")
	}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("expected ErrInvalid cancelling already-cancelled job, got %v", err)
	}

	// M6 + M4: Concurrent SQLite Claim + Enqueue + Finish + Purge barrier test -> ZERO SQLITE_BUSY errors!
	db2, mgr2, store2, authCtx2 := setupSQLiteJobs(t, "jobs_sqlite_conc", 100)
	b, _ := scope.Current(authCtx2)
	const totalJobs = 16
	for i := range totalJobs {
		if err := mgr2.Within(authCtx2, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			return store2.Enqueue(uCtx, jobs.Job{
				ID: fmt.Sprintf("conc-%d", i), Type: "emails.send", Version: 1,
				Owner: b.Ref, Actor: b.Principal, Payload: json.RawMessage(`{}`),
				DueAt: time.Now().UTC().Add(-time.Second), Deadline: time.Now().UTC().Add(time.Hour),
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	var claimed atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for w := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			for {
				cl, err := store2.Claim(ctx, fmt.Sprintf("worker-%d", idx))
				if err != nil {
					t.Errorf("worker %d Claim error (possible SQLITE_BUSY): %v", idx, err)
					return
				}
				if cl == nil {
					return
				}
				if err := store2.Finish(ctx, *cl, true, 0, ""); err != nil {
					t.Errorf("worker %d Finish error: %v", idx, err)
					return
				}
				claimed.Add(1)
			}
		}(w)
	}
	// Also run concurrent Purge + Enqueue alongside Claim/Finish!
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for range 5 {
			if _, err := store2.Purge(ctx); err != nil {
				t.Errorf("concurrent Purge error: %v", err)
				return
			}
		}
	}()
	close(start)
	wg.Wait()
	if claimed.Load() != totalJobs {
		t.Fatalf("expected all %d jobs claimed and finished, got %d", totalJobs, claimed.Load())
	}

	// Verify Purge error when jobs table dropped while queue_counters still exists (covers DELETE error branch after counter lock).
	_, _ = db2.ExecContext(ctx, "DROP TABLE pangolin_jobs_jobs")
	if _, err := store2.Purge(ctx); err == nil {
		t.Fatal("expected Purge error when jobs table dropped")
	}

	// M6 MySQL exact simulation: UPDATE returns RowsAffected == 0 on an already
	// cancel_requested=true processing job, and Cancel falls back to verifying
	// ownership + cancel_requested=true via SELECT and succeeds + records audit!
	db3, _, _, authCtx3 := setupSQLiteJobs(t, "jobs_mysql_recancel", 10)
	reg3, _ := jobs.NewRegistry(1024, jobs.Definition{
		Type: "emails.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	pol3 := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: 500 * time.Millisecond,
		Retention: time.Second, MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10,
	}
	myStore, err := jobsdb.NewStore(db3, dbport.MySQLDialect, reg3, pol3, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	myExec := &mysqlRecancelExec{cancelRequested: true}
	myUOW, err := uow.NewManager(&stubExecResource{exec: myExec}, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := myUOW.Within(authCtx3, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return myStore.Cancel(uCtx, "job-already-cancelling", "tr-my")
	}); err != nil {
		t.Fatalf("MySQL idempotent re-cancel fallback failed: %v", err)
	}
	if myExec.auditInserts != 1 {
		t.Fatalf("expected 1 required audit insert on MySQL re-cancel, got %d", myExec.auditInserts)
	}

	// Exercise MySQL/PG dialect FOR UPDATE branches in Finish and Purge (expected SQLite syntax error).
	_, _ = myStore.Purge(ctx)
	_ = myStore.Finish(ctx, jobs.Claim{Job: makeJob("x", time.Now().Add(time.Hour)), Token: "t"}, true, 0, "")
}

type stubExecResource struct{ exec dbport.Executor }

func (r *stubExecResource) DatabaseKey() string { return r.exec.DatabaseKey() }
func (r *stubExecResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return dbport.WithExecutor(ctx, r), stubExecTx{}, nil
}
func (r *stubExecResource) Bind(context.Context) (dbport.Executor, error) { return r.exec, nil }

type stubExecTx struct{}

func (stubExecTx) Commit(context.Context) error   { return nil }
func (stubExecTx) Rollback(context.Context) error { return nil }

type mysqlRecancelExec struct {
	cancelRequested bool
	auditInserts    int
}

func (*mysqlRecancelExec) DatabaseKey() string { return "mysql-stub" }
func (e *mysqlRecancelExec) Exec(_ context.Context, query string, _ ...any) (dbport.ExecResult, error) {
	if len(query) >= 6 && query[:6] == "INSERT" {
		e.auditInserts++
		return dbport.ExecResult{RowsAffected: 1}, nil
	}
	// Simulate MySQL returning 0 affected rows when cancel_requested is already true.
	return dbport.ExecResult{RowsAffected: 0}, nil
}
func (e *mysqlRecancelExec) QueryRowWrite(context.Context, string, ...any) dbport.Row {
	return boolRow{val: e.cancelRequested}
}
func (e *mysqlRecancelExec) QueryWrite(context.Context, string, ...any) (dbport.Rows, error) {
	return nil, errors.New("unused")
}
func (e *mysqlRecancelExec) Query(context.Context, string, ...any) (dbport.Rows, error) {
	return nil, errors.New("unused")
}
func (e *mysqlRecancelExec) QueryRow(context.Context, string, ...any) dbport.Row {
	return boolRow{val: e.cancelRequested}
}

type boolRow struct{ val bool }

func (r boolRow) Scan(dest ...any) error {
	if len(dest) == 1 {
		if p, ok := dest[0].(*any); ok {
			*p = r.val
		}
	}
	return nil
}
