package http_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	jobshttp "github.com/pangolin-framework/pangolin/platform/jobs/http"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type permAuthz map[string]bool

func (a permAuthz) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

func setupJobsHandler(t *testing.T, auth permAuthz, withCron bool) (*jobshttp.Handler, *jobsdb.Store, uow.UnitOfWorkManager, *clock.Fake, context.Context, func(string, ...any)) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "jobs_http.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(dbport.EngineSQLite),
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"jobs":  jobsdb.MigrationsFor(dbport.EngineSQLite),
		"cron":  jobsdb.CronMigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "cron", DependsOn: []string{"jobs"}, Directory: "cron"},
	}); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES('t1','tenant','t1','active',1)`)

	clk := clock.NewFake(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC))
	reg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type:     "emails.send",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
	}
	st, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, pol, func(ctx context.Context, perm string) error {
		return auth.Authorize(ctx, perm)
	}, jobsdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	var cs *jobsdb.CronStore
	if withCron {
		cs, err = jobsdb.NewCronStore(db, dbport.SQLiteDialect)
		if err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := jobshttp.NewHandler(st, cs, mgr, auth, clk)
	if err != nil {
		t.Fatal(err)
	}
	return h, st, mgr, clk, aCtx, exec
}

func TestJobsHTTPHandler(t *testing.T) {
	if _, err := jobshttp.NewHandler(nil, nil, nil, nil, nil); err == nil {
		t.Fatal("expected error for nil deps")
	}
	allow := permAuthz{
		"jobs.enqueue":                true,
		jobshttp.PermissionRead:       true,
		jobshttp.PermissionReplay:     true,
		jobshttp.PermissionCancel:     true,
		jobshttp.PermissionCronRead:   true,
		jobshttp.PermissionCronManage: true,
	}
	h, st, mgr, clk, aCtx, exec := setupJobsHandler(t, allow, true)
	b, _ := scope.Current(aCtx)

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(aCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Enqueue one job to cancel and one dead job to replay.
	j1 := jobs.Job{
		ID: "job-cancel", Type: "emails.send", Version: 1, Owner: b.Ref, Actor: b.Principal,
		Payload: json.RawMessage(`{}`), DueAt: clk.Now(), Deadline: clk.Now().Add(time.Hour),
	}
	j2 := j1
	j2.ID = "job-dead"
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.Enqueue(uCtx, j1); err != nil {
			return err
		}
		return st.Enqueue(uCtx, j2)
	}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE pangolin_jobs_jobs SET state='dead' WHERE id='job-dead'`)

	// Stats
	rec := do(http.MethodGet, "/jobs/stats", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":1`) || !strings.Contains(rec.Body.String(), `"dead":1`) {
		t.Fatalf("stats = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers")
	}

	// Cancel (empty body allowed, plus missing job -> 400 JOB_INVALID)
	if rec := do(http.MethodPost, "/jobs/job-cancel/cancel", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/jobs/missing/cancel", `{"trace":"tr"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("cancel missing = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/jobs/missing/cancel", `{"trace":"bad trace with spaces"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("cancel bad trace = %d %s", rec.Code, rec.Body.String())
	}

	// Replay dead validation and happy path
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "j"
	}
	overJSON, _ := json.Marshal(map[string]any{"ids": tooMany})
	for _, tc := range []struct {
		body string
		want int
	}{
		{"", http.StatusBadRequest},
		{`{"ids":[]}`, http.StatusBadRequest},
		{string(overJSON), http.StatusBadRequest},
		{`{"ids":["x"],"bad":1}`, http.StatusBadRequest},
		{`{"ids":["x"]} {}`, http.StatusBadRequest},
		{`{"ids":["x"],"trace":"bad trace with spaces"}`, http.StatusBadRequest},
		{`{"ids":["` + strings.Repeat("a", 70000) + `"]}`, http.StatusRequestEntityTooLarge},
	} {
		if rec := do(http.MethodPost, "/jobs/dead/replay", tc.body); rec.Code != tc.want {
			t.Fatalf("replay bad len=%d = %d, want %d", len(tc.body), rec.Code, tc.want)
		}
	}
	// Replay with X-Trace-Id fallback
	req := httptest.NewRequest(http.MethodPost, "/jobs/dead/replay", strings.NewReader(`{"ids":["job-dead"]}`)).WithContext(aCtx)
	req.Header.Set("X-Trace-Id", "hdr-trace-1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"replayed":1`) {
		t.Fatalf("replay = %d %s", rec.Code, rec.Body.String())
	}

	// Cron controls: list empty, pause, resume, trigger, list populated
	if rec := do(http.MethodGet, "/jobs/cron", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"controls":[]`) {
		t.Fatalf("cron empty = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/jobs/cron/nightly/pause", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("cron pause = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/jobs/cron/nightly/resume", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("cron resume = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/jobs/cron/nightly/trigger", ""); rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"triggered"`) {
		t.Fatalf("cron trigger = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/jobs/cron", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"nightly"`) {
		t.Fatalf("cron list = %d %s", rec.Code, rec.Body.String())
	}

	// Replay dead with nil body returns 400; cancel with nil body succeeds.
	req = httptest.NewRequest(http.MethodPost, "/jobs/dead/replay", nil).WithContext(aCtx)
	req.Body = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("nil body replay = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/jobs/missing-nil/cancel", nil).WithContext(aCtx)
	req.Body = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("nil body cancel = %d", rec.Code)
	}

	// Nil cron store -> 501 NOT_IMPLEMENTED
	noCronH, _, _, _, ncCtx, _ := setupJobsHandler(t, allow, false)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/jobs/cron"},
		{http.MethodPost, "/jobs/cron/nightly/pause"},
		{http.MethodPost, "/jobs/cron/nightly/resume"},
		{http.MethodPost, "/jobs/cron/nightly/trigger"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil).WithContext(ncCtx)
		rec := httptest.NewRecorder()
		noCronH.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("nil cron %s %s = %d", tc.method, tc.path, rec.Code)
		}
	}

	// Authorization denials -> 403
	denyH, _, _, _, denyCtx, _ := setupJobsHandler(t, permAuthz{}, true)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/jobs/stats", ""},
		{http.MethodPost, "/jobs/dead/replay", `{"ids":["x"]}`},
		{http.MethodPost, "/jobs/x/cancel", ""},
		{http.MethodGet, "/jobs/cron", ""},
		{http.MethodPost, "/jobs/cron/n/pause", ""},
		{http.MethodPost, "/jobs/cron/n/resume", ""},
		{http.MethodPost, "/jobs/cron/n/trigger", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(denyCtx)
		rec := httptest.NewRecorder()
		denyH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("denied %s %s = %d", tc.method, tc.path, rec.Code)
		}
	}

	// Closed-DB error paths return 500 cleanly.
	closedH, closedCtx, closeDB := setupClosedJobsHandler(t, allow)
	closeDB()
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/jobs/stats", ""},
		{http.MethodPost, "/jobs/dead/replay", `{"ids":["j1"],"trace":"tr"}`},
		{http.MethodPost, "/jobs/j1/cancel", `{"trace":"tr"}`},
		{http.MethodGet, "/jobs/cron", ""},
		{http.MethodPost, "/jobs/cron/nightly/pause", ""},
		{http.MethodPost, "/jobs/cron/nightly/trigger", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(closedCtx)
		rec := httptest.NewRecorder()
		closedH.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("closed %s %s = %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func setupClosedJobsHandler(t *testing.T, auth permAuthz) (*jobshttp.Handler, context.Context, func()) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "jobs_closed.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	reg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type: "emails.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
	}
	st, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, pol, func(ctx context.Context, perm string) error {
		return auth.Authorize(ctx, perm)
	})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := jobsdb.NewCronStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := jobshttp.NewHandler(st, cs, mgr, auth, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h, aCtx, func() { _ = db.Close() }
}

func TestJobsHTTPHandlerCronPauseAndManualTrigger(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "jobs_http_cron.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	sources := migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(dbport.EngineSQLite),
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"jobs":  jobsdb.MigrationsFor(dbport.EngineSQLite),
		"cron":  jobsdb.CronMigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "cron", DependsOn: []string{"jobs"}, Directory: "cron"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_resource_scopes(tenant_id,scope_kind,scope_id,state,version) VALUES('t1','tenant','t1','active',1)`); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC))
	reg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type: "emails.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
	}
	allow := permAuthz{
		jobshttp.PermissionCronRead:   true,
		jobshttp.PermissionCronManage: true,
	}
	st, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, pol, func(ctx context.Context, perm string) error {
		return allow.Authorize(ctx, perm)
	}, jobsdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := jobsdb.NewCronStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := jobshttp.NewHandler(st, cs, mgr, allow, clk)
	if err != nil {
		t.Fatal(err)
	}
	fired := map[string]int{}
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), cs, func(_ context.Context, job jobs.Job) error {
		fired[job.Type]++
		return nil
	}, jobs.WithCronClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	for name, expr := range map[string]string{"paused": "* * * * *", "manual": "0 3 * * *"} {
		if err := sched.Register(jobs.ScheduledJob{
			Name: name, CronExpr: expr, JobType: name, SchemaVersion: 1,
			FixedOwner: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}, Misfire: jobs.MisfireSkip,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]int{"paused/pause": http.StatusNoContent, "manual/trigger": http.StatusAccepted} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/cron/"+path, nil).WithContext(aCtx))
		if rec.Code != want {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	rep, err := sched.Tick(aCtx)
	if err != nil || len(rep.Errors) > 0 {
		t.Fatalf("first Tick = (%+v, %v)", rep, err)
	}
	if fired["paused"] != 0 || fired["manual"] != 1 {
		t.Fatalf("after pause+trigger Tick: paused=%d manual=%d", fired["paused"], fired["manual"])
	}
	// Second tick consumes nothing extra for manual and keeps paused silent.
	rep2, err := sched.Tick(aCtx)
	if err != nil || len(rep2.Errors) > 0 || fired["paused"] != 0 || fired["manual"] != 1 {
		t.Fatalf("second Tick = (%+v, %v) fired=%+v", rep2, err, fired)
	}
	// Resume paused schedule and verify recurring firing resumes.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/cron/paused/resume", nil).WithContext(aCtx))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body.String())
	}
	rep3, err := sched.Tick(aCtx)
	if err != nil || len(rep3.Errors) > 0 || fired["paused"] != 1 {
		t.Fatalf("after resume Tick = (%+v, %v) fired=%+v", rep3, err, fired)
	}
}

func TestJobsHTTPHandlerCronScopeAndDoubleTrigger(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "jobs_http_scope.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	sources := migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(dbport.EngineSQLite),
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"jobs":  jobsdb.MigrationsFor(dbport.EngineSQLite),
		"cron":  jobsdb.CronMigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "cron", DependsOn: []string{"jobs"}, Directory: "cron"},
	}); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC))
	reg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type: "emails.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
	}
	allowOwner := permAuthz{
		jobshttp.PermissionCronRead:   true,
		jobshttp.PermissionCronManage: true,
	}
	st, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, pol, func(ctx context.Context, perm string) error {
		return allowOwner.Authorize(ctx, perm)
	}, jobsdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := jobsdb.NewCronStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	bindTenant := func(tid string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "ops-" + tid}, tid, true
		}
		sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			t.Fatal(err)
		}
		c, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	t1Ctx := bindTenant("t1")
	t2Ctx := bindTenant("t2")

	// Handler without host checker: tenant-scoped operations only.
	hOwner, err := jobshttp.NewHandler(st, cs, mgr, allowOwner, clk)
	if err != nil {
		t.Fatal(err)
	}

	var owners []string
	sched, err := jobs.NewCronScheduler(lock.NewMemory(), cs, func(_ context.Context, j jobs.Job) error {
		owners = append(owners, j.Owner.TenantID)
		return nil
	}, jobs.WithCronClock(clk), jobs.WithCronTenants(func(context.Context) ([]string, error) {
		return []string{"t1", "t2"}, nil
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Register(jobs.ScheduledJob{
		Name: "monthly", CronExpr: "* * * * *", JobType: "emails.send", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip,
	}); err != nil {
		t.Fatal(err)
	}

	// Unbound context -> 403; invalid scope -> 400; ?scope=global without HostChecker -> 403.
	for _, tc := range []struct {
		ctx  context.Context
		path string
		want int
	}{
		{ctx, "/jobs/cron/monthly/trigger", http.StatusForbidden},
		{t1Ctx, "/jobs/cron/monthly/trigger?scope=bad", http.StatusBadRequest},
		{t1Ctx, "/jobs/cron/monthly/trigger?scope=global", http.StatusForbidden},
		{t1Ctx, "/jobs/cron?scope=global", http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		method := http.MethodPost
		if strings.HasPrefix(tc.path, "/jobs/cron?") {
			method = http.MethodGet
		}
		hOwner.ServeHTTP(rec, httptest.NewRequest(method, tc.path, nil).WithContext(tc.ctx))
		if rec.Code != tc.want {
			t.Fatalf("%s %s = %d, want %d (%s)", method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}

	// Tenant t1 triggers twice 1s apart + pauses monthly: both manual triggers fire ONLY t1,
	// while recurring tick still fires t2 (not paused) and skips t1 (paused).
	for range 2 {
		rec := httptest.NewRecorder()
		hOwner.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/trigger", nil).WithContext(t1Ctx))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("t1 trigger = %d %s", rec.Code, rec.Body.String())
		}
		clk.Advance(time.Second)
	}
	rec := httptest.NewRecorder()
	hOwner.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/pause", nil).WithContext(t1Ctx))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("t1 pause = %d %s", rec.Code, rec.Body.String())
	}
	// List visibility isolated per tenant.
	recT2 := httptest.NewRecorder()
	hOwner.ServeHTTP(recT2, httptest.NewRequest(http.MethodGet, "/jobs/cron", nil).WithContext(t2Ctx))
	if recT2.Code != http.StatusOK || strings.Contains(recT2.Body.String(), "monthly") {
		t.Fatalf("t2 list must not see t1 controls: %d %s", recT2.Code, recT2.Body.String())
	}
	recT1 := httptest.NewRecorder()
	hOwner.ServeHTTP(recT1, httptest.NewRequest(http.MethodGet, "/jobs/cron", nil).WithContext(t1Ctx))
	if recT1.Code != http.StatusOK || !strings.Contains(recT1.Body.String(), "monthly") {
		t.Fatalf("t1 list must see monthly: %d %s", recT1.Code, recT1.Body.String())
	}

	rep, err := sched.Tick(ctx)
	if err != nil || len(rep.Errors) != 0 {
		t.Fatalf("Tick = (%+v, %v)", rep, err)
	}
	// Expect exactly 2 manual triggers for t1 and 1 recurring firing for t2.
	counts := map[string]int{}
	for _, o := range owners {
		counts[o]++
	}
	if counts["t1"] != 2 || counts["t2"] != 1 {
		t.Fatalf("after t1 double-trigger + pause, owners=%v (counts=%v), want t1=2 t2=1", owners, counts)
	}

	// Host checker WITHOUT global perm -> 403; WITH global perm -> triggers both t1 and t2.
	hostCtx := bindTenant("host")
	isHost := func(c context.Context) bool {
		b, ok := scope.Current(c)
		return ok && b.Ref.TenantID == "host"
	}
	hHostNoPerm, err := jobshttp.NewHandler(st, cs, mgr, allowOwner, clk, jobshttp.WithHostChecker(isHost))
	if err != nil {
		t.Fatal(err)
	}
	recNoPerm := httptest.NewRecorder()
	hHostNoPerm.ServeHTTP(recNoPerm, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/trigger?scope=global", nil).WithContext(hostCtx))
	if recNoPerm.Code != http.StatusForbidden {
		t.Fatalf("global without perm = %d, want 403", recNoPerm.Code)
	}

	allowGlobal := permAuthz{
		jobshttp.PermissionCronReadGlobal:   true,
		jobshttp.PermissionCronManageGlobal: true,
	}
	hGlobal, err := jobshttp.NewHandler(st, cs, mgr, allowGlobal, clk, jobshttp.WithHostChecker(isHost))
	if err != nil {
		t.Fatal(err)
	}
	recGlobal := httptest.NewRecorder()
	hGlobal.ServeHTTP(recGlobal, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/trigger?scope=global", nil).WithContext(hostCtx))
	if recGlobal.Code != http.StatusAccepted {
		t.Fatalf("global trigger = %d %s", recGlobal.Code, recGlobal.Body.String())
	}
	recGlobalList := httptest.NewRecorder()
	hGlobal.ServeHTTP(recGlobalList, httptest.NewRequest(http.MethodGet, "/jobs/cron?scope=global", nil).WithContext(hostCtx))
	if recGlobalList.Code != http.StatusOK || !strings.Contains(recGlobalList.Body.String(), "monthly") {
		t.Fatalf("global list = %d %s", recGlobalList.Code, recGlobalList.Body.String())
	}
	recGlobalPause := httptest.NewRecorder()
	hGlobal.ServeHTTP(recGlobalPause, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/pause?scope=global", nil).WithContext(hostCtx))
	if recGlobalPause.Code != http.StatusNoContent {
		t.Fatalf("global pause = %d %s", recGlobalPause.Code, recGlobalPause.Body.String())
	}
	owners = nil
	rep2, err := sched.Tick(ctx)
	if err != nil || len(rep2.Errors) != 0 {
		t.Fatalf("global Tick = (%+v, %v)", rep2, err)
	}
	counts2 := map[string]int{}
	for _, o := range owners {
		counts2[o]++
	}
	if counts2["t1"] != 1 || counts2["t2"] != 1 {
		t.Fatalf("after global trigger + pause, owners=%v (counts=%v), want t1=1 t2=1", owners, counts2)
	}
}

func TestJobsHTTPHandlerCronPartialWriteLegacyAndInactiveOwner(t *testing.T) {
	ctx := t.Context()

	// 1. Partial write in TriggerOwnerNow rolls back both queue and control table.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "jobs_http_tx.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	sources := migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(dbport.EngineSQLite),
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"jobs":  jobsdb.MigrationsFor(dbport.EngineSQLite),
		"cron":  jobsdb.CronMigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "cron", DependsOn: []string{"jobs"}, Directory: "cron"},
	}); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC))
	reg, err := jobs.NewRegistry(64<<10, jobs.Definition{
		Type: "emails.send", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pol := jobs.Policy{
		Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
		MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
	}
	allowOwner := permAuthz{
		jobshttp.PermissionCronRead:   true,
		jobshttp.PermissionCronManage: true,
	}
	st, err := jobsdb.NewStore(db, dbport.SQLiteDialect, reg, pol, func(ctx context.Context, perm string) error {
		return allowOwner.Authorize(ctx, perm)
	}, jobsdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := jobsdb.NewCronStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "ops-t1"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	t1Ctx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	hOwner, err := jobshttp.NewHandler(st, cs, mgr, allowOwner, clk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER fail_owner BEFORE INSERT ON pangolin_jobs_cron_owner_controls BEGIN SELECT RAISE(ABORT,'injected'); END;"); err != nil {
		t.Fatal(err)
	}
	rec1 := httptest.NewRecorder()
	hOwner.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/trigger", nil).WithContext(t1Ctx))
	if rec1.Code != http.StatusInternalServerError {
		t.Fatalf("first trigger = %d, want 500", rec1.Code)
	}
	pending, err := cs.ListPendingManualTriggers(ctx, "monthly")
	if err != nil || len(pending) != 0 {
		t.Fatalf("partial write leaked pending triggers: (%+v, %v)", pending, err)
	}
	if _, err := db.ExecContext(ctx, "DROP TRIGGER fail_owner"); err != nil {
		t.Fatal(err)
	}
	rec2 := httptest.NewRecorder()
	hOwner.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/jobs/cron/monthly/trigger", nil).WithContext(t1Ctx))
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("retry trigger = %d", rec2.Code)
	}
	// Active tenants contains only t2 -> t1 manual trigger stays pending with explicit TickError.
	var fired []string
	schedInactive, err := jobs.NewCronScheduler(lock.NewMemory(), cs, func(_ context.Context, j jobs.Job) error {
		fired = append(fired, j.Owner.TenantID)
		return nil
	}, jobs.WithCronClock(clk), jobs.WithCronTenants(func(context.Context) ([]string, error) {
		return []string{"t2"}, nil
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := schedInactive.Register(jobs.ScheduledJob{
		Name: "monthly", CronExpr: "0 0 1 1 *", JobType: "emails.send", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip,
	}); err != nil {
		t.Fatal(err)
	}
	repInact, err := schedInactive.Tick(ctx)
	if err != nil || len(repInact.Errors) != 1 || len(fired) != 0 {
		t.Fatalf("inactive owner Tick = (%+v, %v) fired=%v", repInact, err, fired)
	}
	pendingAfter, err := cs.ListPendingManualTriggers(ctx, "monthly")
	if err != nil || len(pendingAfter) != 1 {
		t.Fatalf("inactive owner trigger must remain pending: (%+v, %v)", pendingAfter, err)
	}
	// Once t1 becomes active again, retry dispatches exactly once.
	schedActive, err := jobs.NewCronScheduler(lock.NewMemory(), cs, func(_ context.Context, j jobs.Job) error {
		fired = append(fired, j.Owner.TenantID)
		return nil
	}, jobs.WithCronClock(clk), jobs.WithCronTenants(func(context.Context) ([]string, error) {
		return []string{"t1", "t2"}, nil
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := schedActive.Register(jobs.ScheduledJob{
		Name: "monthly", CronExpr: "0 0 1 1 *", JobType: "emails.send", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip,
	}); err != nil {
		t.Fatal(err)
	}
	repAct, err := schedActive.Tick(ctx)
	if err != nil || len(repAct.Errors) != 0 || len(fired) != 1 || fired[0] != "t1" {
		t.Fatalf("retry active Tick = (%+v, %v) fired=%v", repAct, err, fired)
	}

	// 2. Legacy 4960012 manual_trigger_at row is migrated by 4960013 and dispatched once.
	resLeg, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "jobs_http_legacy.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	dbLeg := resLeg.Pool()
	t.Cleanup(func() {
		if cerr := dbLeg.Close(); cerr != nil {
			t.Errorf("dbLeg.Close: %v", cerr)
		}
	})
	ddl, err := fs.ReadFile(jobsdb.CronMigrationsFor(dbport.EngineSQLite), "4960012_jobs_cron_control.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbLeg.ExecContext(ctx, strings.Split(string(ddl), "-- +goose Down")[0]); err != nil {
		t.Fatal(err)
	}
	ts := dbport.TimestampParam(dbport.SQLiteDialect, time.Date(2026, 12, 26, 1, 58, 0, 0, time.UTC))
	if _, err := dbLeg.ExecContext(ctx, "INSERT INTO pangolin_jobs_cron_controls (schedule_name,paused,manual_trigger_at,updated_by,updated_at) VALUES ('monthly',1,?,'operator',?)", ts, ts); err != nil {
		t.Fatal(err)
	}
	runnerLeg, err := migration.New(dbLeg, dbport.SQLiteDialect, sources, 0, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runnerLeg.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "cron", DependsOn: []string{"jobs"}, Directory: "cron"},
	}); err != nil {
		t.Fatal(err)
	}
	csLeg, err := jobsdb.NewCronStore(dbLeg, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	var legOwners []string
	schedLeg, err := jobs.NewCronScheduler(lock.NewMemory(), csLeg, func(_ context.Context, j jobs.Job) error {
		legOwners = append(legOwners, j.Owner.TenantID)
		return nil
	}, jobs.WithCronClock(clk), jobs.WithCronTenants(func(context.Context) ([]string, error) {
		return []string{"t1", "t2"}, nil
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := schedLeg.Register(jobs.ScheduledJob{
		Name: "monthly", CronExpr: "0 0 1 1 *", JobType: "emails.send", SchemaVersion: 1, PerTenant: true, Misfire: jobs.MisfireSkip,
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rep, rErr := schedLeg.Tick(ctx)
		if rErr != nil || len(rep.Errors) != 0 {
			t.Fatalf("legacy Tick = (%+v, %v)", rep, rErr)
		}
		clk.Advance(time.Minute)
	}
	ctrl, found, err := csLeg.GetControl(ctx, "monthly")
	if err != nil || !found || ctrl.ManualTriggerAt != nil || len(legOwners) != 2 {
		t.Fatalf("legacy trigger after 2 ticks = (owners=%v, ctrl=%+v, found=%v, err=%v)", legOwners, ctrl, found, err)
	}
}
