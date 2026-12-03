package database_test

import (
	"context"
	"database/sql"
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
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	_ "modernc.org/sqlite"
)

type staticTenantAuthority struct{}

func (staticTenantAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	return "1", nil
}

func TestJobsMigrationsForAllEngines(t *testing.T) {
	for _, engine := range []dbport.Engine{
		dbport.EnginePostgres,
		dbport.EngineMySQL,
		dbport.EngineSQLite,
		dbport.Engine("default"),
	} {
		fsys := jobsdb.MigrationsFor(engine)
		entries, err := fs.ReadDir(fsys, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%q): entries=%d err=%v", engine, len(entries), err)
		}
	}
}

func setupSQLiteJobs(t *testing.T, name string, maxPending int) (*sql.DB, uow.UnitOfWorkManager, *jobsdb.Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), name+".db")
	sqlRes, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqlRes.Pool().Close() })
	db := sqlRes.Pool()
	sources := migration.JoinFS(map[string]fs.FS{
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"audit": audit.MigrationsFor(dbport.EngineSQLite),
		"jobs":  jobsdb.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 9999999)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
	}); err != nil {
		t.Fatalf("Apply jobs+audit migrations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES('t1','tenant','t1','active',1)`); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	reg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type:     "emails.send",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatalf("jobs.NewRegistry: %v", err)
	}
	policy := jobs.Policy{
		Lease:            5 * time.Second,
		ExecutionTimeout: 3 * time.Second,
		CleanupTimeout:   time.Second,
		PollInterval:     50 * time.Millisecond,
		RetryInitial:     50 * time.Millisecond,
		RetryMax:         500 * time.Millisecond,
		Retention:        time.Second,
		MaxAttempts:      2,
		Concurrency:      1,
		BatchSize:        1,
		MaxPending:       maxPending,
		JitterFraction:   0,
	}
	allow := func(context.Context, string) error { return nil }
	store, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, policy, allow)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mgr, err := uow.NewManager(sqlRes, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}
	resolver, err := tenancy.NewResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return user, "t1", true
	}, staticTenantAuthority{})
	if err != nil {
		t.Fatalf("tenancy.NewResolver: %v", err)
	}
	sreg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority:  staticTenantAuthority{},
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("scope.NewRegistry: %v", err)
	}
	resolved, err := resolver.Resolve(ctx, "t1", "")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	bound, err := sreg.Bind(resolved, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return db, mgr, store, bound
}

func makeJob(id string, deadline time.Time) jobs.Job {
	return jobs.Job{
		ID:       id,
		Type:     "emails.send",
		Version:  1,
		Owner:    scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Actor:    scope.PrincipalRef{Kind: "user", ID: "u1"},
		DueAt:    time.Now().UTC().Add(-time.Second),
		Deadline: deadline,
		Payload:  json.RawMessage(`{"to":"a@b.c"}`),
	}
}

func TestJobsStoreFullLifecycle(t *testing.T) {
	db, mgr, store, authCtx := setupSQLiteJobs(t, "jobs_store_full", 2)
	reg, _ := jobs.NewRegistry(64<<10, jobs.Definition{
		Type:     "emails.send",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	validPolicy := jobs.Policy{
		Lease:            5 * time.Second,
		ExecutionTimeout: 3 * time.Second,
		CleanupTimeout:   time.Second,
		PollInterval:     50 * time.Millisecond,
		RetryInitial:     50 * time.Millisecond,
		RetryMax:         500 * time.Millisecond,
		Retention:        time.Second,
		MaxAttempts:      2,
		Concurrency:      1,
		BatchSize:        1,
		MaxPending:       2,
		JitterFraction:   0,
	}
	allow := func(context.Context, string) error { return nil }

	if _, err := jobsdb.NewStore(nil, dbport.SQLiteDialect, reg, validPolicy, allow); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil db, got %v", err)
	}
	if _, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, jobs.Policy{}, allow); err == nil {
		t.Fatalf("expected error for invalid policy")
	}

	j1 := makeJob("job-1", time.Now().UTC().Add(time.Hour))
	j2 := makeJob("job-2", time.Now().UTC().Add(time.Hour))
	j3 := makeJob("job-3", time.Now().UTC().Add(time.Hour))
	if err := store.Enqueue(context.Background(), j1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Enqueue without scope: %v", err)
	}
	denyStore, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, validPolicy, func(context.Context, string) error { return scope.ErrDenied })
	if err != nil {
		t.Fatalf("NewStore denyStore: %v", err)
	}
	if err := denyStore.Enqueue(authCtx, j1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Enqueue denied: %v", err)
	}
	badJob := j1
	badJob.Type = "unregistered"
	if err := store.Enqueue(authCtx, badJob); err == nil {
		t.Fatalf("Enqueue unregistered job should fail")
	}
	if err := store.Enqueue(authCtx, j1); err == nil {
		t.Fatalf("Enqueue outside UOW should fail")
	}

	err = mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Enqueue(txCtx, j1); err != nil {
			return err
		}
		return store.Enqueue(txCtx, j2)
	})
	if err != nil {
		t.Fatalf("Enqueue j1+j2: %v", err)
	}
	err = mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Enqueue(txCtx, j3)
	})
	if !errors.Is(err, jobs.ErrCapacity) {
		t.Fatalf("expected ErrCapacity on 3rd job, got %v", err)
	}

	st, err := store.Stats(authCtx)
	if err != nil || st.Pending != 2 {
		t.Fatalf("Stats pending: %+v err=%v", st, err)
	}

	if _, err := store.Claim(authCtx, ""); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("Claim empty worker: %v", err)
	}
	c1, err := store.Claim(authCtx, "w1")
	if err != nil || c1 == nil || c1.Job.ID != "job-1" {
		t.Fatalf("Claim j1: %+v err=%v", c1, err)
	}
	if cancelled, err := store.Cancelled(authCtx, *c1); err != nil || cancelled {
		t.Fatalf("Cancelled active: %v err=%v", cancelled, err)
	}
	if err := store.Release(authCtx, *c1); err != nil {
		t.Fatalf("Release j1: %v", err)
	}
	if err := store.Release(authCtx, *c1); !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("stale Release expected ErrLeaseLost, got %v", err)
	}
	if _, err := store.Cancelled(authCtx, *c1); !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("stale Cancelled expected ErrLeaseLost, got %v", err)
	}

	// Claim j1 (attempt 1) -> Release -> Claim again (j2 has older due_at so make j2 due later first).
	// Claim j1 again (attempts=2 == MaxAttempts) -> Finish(false) transitions to dead!
	c1, err = store.Claim(authCtx, "w1")
	if err != nil || c1 == nil {
		t.Fatalf("Claim #2: %+v err=%v", c1, err)
	}
	if err := store.Finish(authCtx, *c1, false, 0, "boom"); err != nil {
		t.Fatalf("Finish #1: %v", err)
	}
	if err := store.Finish(authCtx, *c1, true, 0, ""); !errors.Is(err, jobs.ErrLeaseLost) {
		t.Fatalf("stale Finish expected ErrLeaseLost, got %v", err)
	}
	// If c1 was job-2 (attempt 1, returned to pending), claim again to get job-1 (attempt 2 -> dead).
	if c1.Job.ID != "job-1" {
		c1, err = store.Claim(authCtx, "w1")
		if err != nil || c1 == nil {
			t.Fatalf("Claim #3: %+v err=%v", c1, err)
		}
		if err := store.Finish(authCtx, *c1, false, 0, "boom"); err != nil {
			t.Fatalf("Finish dead: %v", err)
		}
	}
	deadID := c1.Job.ID

	st, err = store.Stats(authCtx)
	if err != nil || st.Dead != 1 {
		t.Fatalf("Stats dead: %+v err=%v", st, err)
	}
	if err := denyStore.Replay(authCtx, deadID, "tr-1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Replay denied: %v", err)
	}
	if err := store.Replay(context.Background(), deadID, "tr-1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Replay missing scope: %v", err)
	}
	if err := store.Replay(authCtx, deadID, "tr-1"); err == nil {
		t.Fatalf("Replay outside UOW should fail")
	}
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Replay(txCtx, deadID, "tr-replay")
	}); err != nil {
		t.Fatalf("Replay dead job: %v", err)
	}
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Replay(txCtx, deadID, "tr-replay-2")
	}); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("expected ErrInvalid replaying pending job, got %v", err)
	}

	c1, err = store.Claim(authCtx, "w1")
	if err != nil || c1 == nil {
		t.Fatalf("Claim first pending: %+v err=%v", c1, err)
	}
	if err := store.Finish(authCtx, *c1, true, 0, ""); err != nil {
		t.Fatalf("Finish succeeded: %v", err)
	}

	c2, err := store.Claim(authCtx, "w1")
	if err != nil || c2 == nil {
		t.Fatalf("Claim second pending: %+v err=%v", c2, err)
	}
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Cancel(txCtx, c2.Job.ID, "tr-cancel")
	}); err != nil {
		t.Fatalf("Cancel processing job: %v", err)
	}
	if cancelled, err := store.Cancelled(authCtx, *c2); err != nil || !cancelled {
		t.Fatalf("Cancelled after Cancel: %v err=%v", cancelled, err)
	}
	if err := store.Finish(authCtx, *c2, true, 0, ""); !errors.Is(err, jobs.ErrCancelled) {
		t.Fatalf("Finish after cancel expected ErrCancelled, got %v", err)
	}

	if empty, err := store.Claim(authCtx, "w1"); err != nil || empty != nil {
		t.Fatalf("Claim empty: %+v err=%v", empty, err)
	}

	old := dbport.TimestampParam(dbport.SQLiteDialect, time.Now().UTC().Add(-time.Hour))
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_jobs_jobs SET finished_at = ?`, old)
	purged, err := store.Purge(authCtx)
	if err != nil || purged != 2 {
		t.Fatalf("Purge expected 2, got %d err=%v", purged, err)
	}

	pastDeadline := makeJob("job-expired", time.Now().UTC().Add(time.Hour))
	corruptJob := makeJob("job-corrupt", time.Now().UTC().Add(time.Hour))
	corruptJob.DueAt = pastDeadline.DueAt.Add(-time.Second)
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := store.Enqueue(txCtx, pastDeadline); err != nil {
			return err
		}
		return store.Enqueue(txCtx, corruptJob)
	}); err != nil {
		t.Fatalf("Enqueue expired+corrupt: %v", err)
	}
	expiredAt := dbport.TimestampParam(dbport.SQLiteDialect, time.Now().UTC().Add(-time.Minute))
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_jobs_jobs SET deadline = ? WHERE id = 'job-expired'`, expiredAt)
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_jobs_jobs SET document = '{bad' WHERE id = 'job-corrupt'`)
	// corruptJob has a strictly earlier DueAt (-1s) so Claim deterministically picks it first across Windows and Linux clocks.
	if _, err := store.Claim(authCtx, "w1"); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("Claim corrupt expected ErrInvalid, got %v", err)
	}
	if c, err := store.Claim(authCtx, "w1"); err != nil || c != nil {
		t.Fatalf("Claim expired: c=%+v err=%v", c, err)
	}

	_, _ = db.ExecContext(authCtx, `DELETE FROM pangolin_jobs_jobs`)
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_jobs_queue_counters SET used_count = 0 WHERE queue = 'jobs'`)
	jCancel := makeJob("job-cancel-pend", time.Now().UTC().Add(time.Hour))
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Enqueue(txCtx, jCancel)
	}); err != nil {
		t.Fatalf("Enqueue jCancel: %v", err)
	}
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_jobs_jobs SET cancel_requested = 1 WHERE id = 'job-cancel-pend'`)
	if c, err := store.Claim(authCtx, "w1"); err != nil || c != nil {
		t.Fatalf("Claim cancel_requested pending: c=%+v err=%v", c, err)
	}

	// Verify closed DB error paths on Claim, Finish, Cancelled, Release, Purge, Stats.
	_ = db.Close()
	if _, err := store.Claim(authCtx, "w1"); err == nil {
		t.Fatalf("Claim on closed DB should fail")
	}
	if err := store.Finish(authCtx, *c1, true, 0, ""); err == nil {
		t.Fatalf("Finish on closed DB should fail")
	}
	if _, err := store.Cancelled(authCtx, *c1); err == nil {
		t.Fatalf("Cancelled on closed DB should fail")
	}
	if err := store.Release(authCtx, *c1); err == nil {
		t.Fatalf("Release on closed DB should fail")
	}
	if _, err := store.Purge(authCtx); err == nil {
		t.Fatalf("Purge on closed DB should fail")
	}
	if _, err := store.Stats(authCtx); err == nil {
		t.Fatalf("Stats on closed DB should fail")
	}
}
