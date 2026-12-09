package processmanager_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testScopeProvider struct {
	kinds []string
}

func (p testScopeProvider) Kinds() []string { return p.kinds }
func (p testScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "rev-1"}, nil
}
func (p testScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func orgScopedCtx(t *testing.T, tenantID, kind, scopeID string, principal scope.PrincipalRef) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return principal, tenantID, true
		},
		testScopeProvider{kinds: []string{"tenant", "org.enterprise", "org.organization"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: kind, ID: scopeID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

// realJobsTimeoutAdapter bridges platform/jobs/database.Store to processmanager.TimeoutScheduler.
type realJobsTimeoutAdapter struct {
	store *jobsdb.Store
	mgr   uow.UnitOfWorkManager
}

func (a *realJobsTimeoutAdapter) ScheduleTimeout(ctx context.Context, job jobs.Job) error {
	return a.store.Enqueue(ctx, job)
}

func (a *realJobsTimeoutAdapter) CancelTimeout(ctx context.Context, jobID string) error {
	return a.mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return a.store.Cancel(txCtx, jobID, "saga-cancel")
	})
}

type failingTimeouts struct {
	scheduleErr error
	cancelErr   error
	scheduled   []jobs.Job
	cancelled   []string
	cancelInUOW bool
}

func (f *failingTimeouts) ScheduleTimeout(_ context.Context, j jobs.Job) error {
	if f.scheduleErr != nil {
		return f.scheduleErr
	}
	f.scheduled = append(f.scheduled, j)
	return nil
}

func (f *failingTimeouts) CancelTimeout(ctx context.Context, jobID string) error {
	if _, active := uow.Current(ctx); active {
		f.cancelInUOW = true
	}
	f.cancelled = append(f.cancelled, jobID)
	return f.cancelErr
}

// faultPMStore wraps processmanager.Store to inject deterministic failures or return mismatched owners.
type faultPMStore struct {
	processmanager.Store
	getErr      error
	insertErr   error
	updateErr   error
	overrideRow *processmanager.Instance
}

func (f *faultPMStore) GetByCorrelation(ctx context.Context, tenantID, processType, correlationID string) (processmanager.Instance, bool, error) {
	if f.getErr != nil {
		return processmanager.Instance{}, false, f.getErr
	}
	if f.overrideRow != nil {
		return *f.overrideRow, true, nil
	}
	return f.Store.GetByCorrelation(ctx, tenantID, processType, correlationID)
}

func (f *faultPMStore) Insert(ctx context.Context, inst processmanager.Instance) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	return f.Store.Insert(ctx, inst)
}

func (f *faultPMStore) Update(ctx context.Context, inst processmanager.Instance, expectedVersion int64) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	return f.Store.Update(ctx, inst, expectedVersion)
}

func TestPM1_RealJobsStoreActorOwnerAndNonPoisoningCancel(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "pm_jobs.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()

	sources := migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(d.Engine),
		"scope": migration.ScopeMigrationsFor(d.Engine),
		"jobs":  jobsdb.MigrationsFor(d.Engine),
		"pm":    pmdb.MigrationsFor(d.Engine),
	})
	mig, err := migration.New(res.Pool(), d, sources, 4800012, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "pm", DependsOn: []string{"jobs"}, Directory: "pm"},
	}); err != nil {
		t.Fatal(err)
	}
	// Seed resource_scopes catalog row required by jobs FK.
	if _, err := res.Pool().Exec(
		"INSERT INTO pangolin_resource_scopes(tenant_id, scope_kind, scope_id, state, version) VALUES(?,?,?,?,?)",
		"t1", "org.organization", "org-1", "active", 1,
	); err != nil {
		t.Fatal(err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	pmStore, err := pmdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}

	// Wire runner first so its TimeoutJobDefinition can register in jobs.Registry!
	baseNow := time.Now().UTC().Add(-time.Minute)
	var runner *processmanager.Runner
	runner, err = processmanager.NewRunner(pmStore, processmanager.WithClock(clock.Func(func() time.Time { return baseNow })))
	if err != nil {
		t.Fatal(err)
	}
	jobReg, err := jobs.NewRegistry(64<<10, runner.TimeoutJobDefinition(mgr))
	if err != nil {
		t.Fatal(err)
	}
	jobPolicy := jobs.Policy{
		Lease: 10 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
		Retention: time.Millisecond, MaxAttempts: 3, Concurrency: 1, BatchSize: 1, MaxPending: 20,
	}
	jobStore, err := jobsdb.NewStore(res.Pool(), d, jobReg, jobPolicy, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	adapter := &realJobsTimeoutAdapter{store: jobStore, mgr: mgr}
	runner, err = processmanager.NewRunner(pmStore,
		processmanager.WithTimeoutScheduler(adapter),
		processmanager.WithClock(clock.Func(func() time.Time { return baseNow })),
	)
	if err != nil {
		t.Fatal(err)
	}

	var compSawToken string
	def := processmanager.NewDefinition("real_saga", "init").
		OnStartEvent("s.start", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.SetState("waiting")
			sc.RecordStep("  step_one  ")
			sc.RecordStep("   ") // ignored
			_, err := sc.ScheduleTimeout(10 * time.Second)
			return err
		}).
		OnEvent("s.extend", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			_, err := sc.ScheduleTimeout(20 * time.Second)
			return err
		}).
		OnEvent("s.fail", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.TriggerCompensation("abort")
			return nil
		}).
		Compensate("step_one", func(_ context.Context, sc *processmanager.SagaContext) error {
			compSawToken = sc.TimeoutToken()
			return nil
		})
	if err := runner.Register(def); err != nil {
		t.Fatal(err)
	}

	actor := scope.PrincipalRef{Kind: "user", ID: "alice-real"}
	ctxOrg := orgScopedCtx(t, "t1", "org.organization", "org-1", actor)

	// 1. Start Saga -> Enqueue in real jobsdb.Store succeeds ONLY because Owner==b.Ref && Actor==b.Principal!
	if err := mgr.Within(ctxOrg, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-1",
			Type: "s.start", CorrelationID: "c-real-1",
		})
	}); err != nil {
		t.Fatalf("start with real jobsdb.Store failed: %v", err)
	}

	// Claim and Finish the first timeout job so it is ALREADY terminal ('succeeded') in jobsdb!
	claim, err := jobStore.Claim(context.Background(), "worker-1")
	if err != nil || claim == nil {
		t.Fatalf("expected timeout job claimable: claim=%+v err=%v", claim, err)
	}
	if claim.Job.Actor != actor || claim.Job.Owner != (scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"}) {
		t.Fatalf("wrong job Actor/Owner: actor=%+v owner=%+v", claim.Job.Actor, claim.Job.Owner)
	}
	if err := jobStore.Finish(context.Background(), *claim, true, 0, ""); err != nil {
		t.Fatal(err)
	}

	// 2. Reschedule timeout when previous job is ALREADY terminal!
	// Previously, jobsdb.Store.Cancel called uow.Fail(ctx, jobs.ErrInvalid) and POISONED the business UOW!
	// Now, business UOW MUST commit cleanly with the new TimeoutToken!
	if err := mgr.Within(ctxOrg, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-1",
			Type: "s.extend", CorrelationID: "c-real-1",
		})
	}); err != nil {
		t.Fatalf("reschedule after terminal timeout job poisoned UOW! err=%v", err)
	}
	inst, err := runner.Get(ctxOrg, "real_saga", "c-real-1")
	if err != nil || inst.TimeoutToken == "" || inst.TimeoutToken == claim.Job.ID {
		t.Fatalf("expected new timeout token persisted, got %+v %v", inst, err)
	}

	// 3. TriggerCompensation clears TimeoutToken immediately (before Compensate runs), trims RecordStep,
	// and cancels the pending second timeout job post-commit cleanly!
	if err := mgr.Within(ctxOrg, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-1",
			Type: "s.fail", CorrelationID: "c-real-1",
		})
	}); err != nil {
		t.Fatalf("TriggerCompensation failed: %v", err)
	}
	if compSawToken != "" {
		t.Fatalf("expected TimeoutToken cleared before compensation ran, saw %q", compSawToken)
	}
	instDone, err := runner.Get(ctxOrg, "real_saga", "c-real-1")
	if err != nil || !instDone.Failed || !instDone.Completed || instDone.TimeoutToken != "" {
		t.Fatalf("expected compensated/completed with empty TimeoutToken, got %+v %v", instDone, err)
	}
}

func TestPM1_ScheduleFailureRollbackAndDetachedCancel(t *testing.T) {
	st, mgr, cleanup := openPM(t)
	defer cleanup()

	ft := &failingTimeouts{cancelErr: errors.New("already terminal")}
	runner, err := processmanager.NewRunner(st, processmanager.WithTimeoutScheduler(ft))
	if err != nil {
		t.Fatal(err)
	}

	var tokenAfterFailedSchedule string
	def := processmanager.NewDefinition("pm1_edge", "init").
		OnStartEvent("go", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			_, err := sc.ScheduleTimeout(time.Minute)
			return err
		}).
		OnEvent("resched_fail", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			_, err := sc.ScheduleTimeout(2 * time.Minute)
			tokenAfterFailedSchedule = sc.TimeoutToken()
			return err
		}).
		OnEvent("complete_and_rollback", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.Complete()
			return errors.New("rollback after complete")
		})
	_ = runner.Register(def)

	ctx := scopedCtx(t, "t1")
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "c1"})
	}); err != nil {
		t.Fatal(err)
	}
	origTok := ft.scheduled[0].ID

	// ScheduleTimeout fails: sc.TimeoutToken was cleared before attempting ScheduleTimeout,
	// AND because UOW rolled back, CancelTimeout MUST NOT be called for origTok!
	ft.scheduleErr = errors.New("queue full")
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "resched_fail", CorrelationID: "c1"})
	}); !errors.Is(err, ft.scheduleErr) {
		t.Fatalf("expected scheduleErr, got %v", err)
	}
	if tokenAfterFailedSchedule != "" {
		t.Fatalf("expected TimeoutToken cleared before ScheduleTimeout attempt, got %q", tokenAfterFailedSchedule)
	}
	if len(ft.cancelled) != 0 {
		t.Fatalf("rollback must NOT cancel previous timeout! cancelled=%v", ft.cancelled)
	}
	ft.scheduleErr = nil

	// Complete followed by rollback MUST NOT cancel origTok!
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "complete_and_rollback", CorrelationID: "c1"})
	}); err == nil {
		t.Fatal("expected rollback error")
	}
	if len(ft.cancelled) != 0 {
		t.Fatalf("rolled-back Complete must NOT cancel timeout! cancelled=%v", ft.cancelled)
	}

	// Normal reschedule -> post-commit cancel runs OUTSIDE active UOW (uow.Detach),
	// and even when CancelTimeout returns an error, the committed UOW succeeds!
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "resched_fail", CorrelationID: "c1"})
	}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(ft.cancelled) != 1 || ft.cancelled[0] != origTok {
		t.Fatalf("expected post-commit cancel of %s, got %v", origTok, ft.cancelled)
	}
	if ft.cancelInUOW {
		t.Fatal("CancelTimeout must NOT run inside the active business UOW")
	}
}

func TestPM2_EmptyTenantAndCrossScopeOwnerIsolation(t *testing.T) {
	st, mgr, cleanup := openPM(t)
	defer cleanup()

	ft := &failingTimeouts{}
	runner, err := processmanager.NewRunner(st, processmanager.WithTimeoutScheduler(ft))
	if err != nil {
		t.Fatal(err)
	}
	def := processmanager.NewDefinition("iso_saga", "init").
		OnStartEvent("start", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.SetState("started:" + sc.TenantID())
			_, err := sc.ScheduleTimeout(time.Minute)
			return err
		}).
		OnTimeout(func(_ context.Context, sc *processmanager.SagaContext) error {
			sc.SetState("timed_out")
			sc.Complete()
			return nil
		})
	_ = runner.Register(def)

	p := scope.PrincipalRef{Kind: "service", ID: "saga-worker"}
	ctxOrgA := orgScopedCtx(t, "t1", "org.organization", "org-a", p)
	ctxOrgB := orgScopedCtx(t, "t1", "org.organization", "org-b", p)

	// 1. Empty TenantID, whitespace TenantID, mismatched ScopeKind/ScopeID, half-specified scope -> scope.ErrDenied!
	if err := mgr.Within(ctxOrgA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		for _, badEnv := range []distributed.Envelope{
			{TenantID: "", Type: "start", CorrelationID: "c1"},
			{TenantID: "   ", Type: "start", CorrelationID: "c1"},
			{TenantID: "t2", Type: "start", CorrelationID: "c1"},
			{TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-b", Type: "start", CorrelationID: "c1"},
			{TenantID: "t1", ScopeKind: "tenant", ScopeID: "org-a", Type: "start", CorrelationID: "c1"},
			{TenantID: "t1", ScopeKind: "org.organization", ScopeID: "", Type: "start", CorrelationID: "c1"},
			{TenantID: "t1", ScopeKind: "", ScopeID: "org-a", Type: "start", CorrelationID: "c1"},
		} {
			if err := runner.HandleInboxEvent(uctx, badEnv); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("expected scope.ErrDenied for %+v, got %v", badEnv, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Both org-a and org-b in the SAME tenant can own independent Sagas with the SAME (process_type, correlation_id)!
	if err := mgr.Within(ctxOrgA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-a",
			Type: "start", CorrelationID: "shared-corr",
		})
	}); err != nil {
		t.Fatalf("org-a start: %v", err)
	}
	tokA := ft.scheduled[0].ID

	// org-b cannot Get org-a's Saga before creating its own!
	if _, err := runner.Get(ctxOrgB, "iso_saga", "shared-corr"); !errors.Is(err, processmanager.ErrNotFound) {
		t.Fatalf("org-b Get leaked org-a Saga! err=%v", err)
	}
	// org-b cannot fire org-a's timeout token!
	if err := mgr.Within(ctxOrgB, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		fired, err := runner.HandleTimeout(uctx, "iso_saga", "shared-corr", tokA)
		if err != nil || fired {
			t.Fatalf("org-b fired org-a timeout! fired=%v err=%v", fired, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// org-b starts its OWN Saga with the SAME correlation_id "shared-corr" — no unique constraint collision!
	if err := mgr.Within(ctxOrgB, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{
			TenantID: "t1", ScopeKind: "org.organization", ScopeID: "org-b",
			Type: "start", CorrelationID: "shared-corr",
		})
	}); err != nil {
		t.Fatalf("org-b start with same correlation_id failed: %v", err)
	}
	instA, err := runner.Get(ctxOrgA, "iso_saga", "shared-corr")
	if err != nil || instA.ScopeID != "org-a" {
		t.Fatalf("instA: %+v %v", instA, err)
	}
	instB, err := runner.Get(ctxOrgB, "iso_saga", "shared-corr")
	if err != nil || instB.ScopeID != "org-b" || instB.ID == instA.ID {
		t.Fatalf("instB: %+v %v", instB, err)
	}

	// Defensive owner check when a misbehaving custom store returns a mismatched-owner row!
	fs := &faultPMStore{Store: st, overrideRow: &instA}
	rFault, _ := processmanager.NewRunner(fs)
	_ = rFault.Register(def)
	if _, err := rFault.Get(ctxOrgB, "iso_saga", "shared-corr"); !errors.Is(err, processmanager.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on mismatched store row in Get, got %v", err)
	}
	_ = mgr.Within(ctxOrgB, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := rFault.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "start", CorrelationID: "shared-corr"}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected scope.ErrDenied on mismatched store row in HandleInboxEvent, got %v", err)
		}
		if _, err := rFault.HandleTimeout(uctx, "iso_saga", "shared-corr", tokA); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected scope.ErrDenied on mismatched store row in HandleTimeout, got %v", err)
		}
		return nil
	})
}

func TestPM3PM4_TimeoutJobIDVerificationJSONAndStoreErrorPropagation(t *testing.T) {
	st, mgr, cleanup := openPM(t)
	defer cleanup()

	fs := &faultPMStore{Store: st}
	runner, err := processmanager.NewRunner(fs)
	if err != nil {
		t.Fatal(err)
	}
	var handlerErr, compErr, timeoutErr error
	def := processmanager.NewDefinition("pm3_err", "init").
		OnStartEvent("go", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.RecordStep("s1")
			if handlerErr != nil {
				return handlerErr
			}
			if compErr != nil {
				sc.TriggerCompensation("fail")
			}
			return nil
		}).
		OnTimeout(func(_ context.Context, sc *processmanager.SagaContext) error {
			if timeoutErr != nil {
				return timeoutErr
			}
			if compErr != nil {
				sc.TriggerCompensation("to-fail")
			}
			return nil
		}).
		Compensate("s1", func(_ context.Context, _ *processmanager.SagaContext) error {
			return compErr
		})
	_ = runner.Register(def)

	// 1. TimeoutJobDefinition Validate rejects whitespace-only fields, Handle rejects p.JobID != j.ID!
	jd := runner.TimeoutJobDefinition(mgr)
	for _, badRaw := range []string{
		`{bad`,
		`{"process_type":"   ","correlation_id":"c1","job_id":"j1"}`,
		`{"process_type":"pm3_err","correlation_id":"   ","job_id":"j1"}`,
		`{"process_type":"pm3_err","correlation_id":"c1","job_id":"   "}`,
	} {
		if err := jd.Validate(json.RawMessage(badRaw)); err == nil {
			t.Fatalf("expected Validate error for %s", badRaw)
		}
	}
	ctx := scopedCtx(t, "t1")
	if err := jd.Handle(ctx, jobs.Job{ID: "j1", Payload: json.RawMessage(`{bad`)}); err == nil {
		t.Fatal("expected unmarshal error in Handle")
	}
	if err := jd.Handle(ctx, jobs.Job{ID: "j1", Payload: json.RawMessage(`{"process_type":" ","correlation_id":"c","job_id":"j1"}`)}); !errors.Is(err, processmanager.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on whitespace payload in Handle, got %v", err)
	}
	if err := jd.Handle(ctx, jobs.Job{ID: "j-actual", Payload: json.RawMessage(`{"process_type":"pm3_err","correlation_id":"c","job_id":"j-forged"}`)}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied on job_id mismatch, got %v", err)
	}
	if err := jd.Handle(ctx, jobs.Job{ID: "", Payload: json.RawMessage(`{"process_type":"pm3_err","correlation_id":"c","job_id":"j1"}`)}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied on empty j.ID, got %v", err)
	}

	// 2. Corrupted inst.Data JSON propagates unmarshal error in HandleInboxEvent & HandleTimeout!
	now := time.Now().UTC()
	badRow := processmanager.Instance{
		ID: "pmi_corrupt", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ProcessType: "pm3_err", CorrelationID: "corrupt", State: "init",
		Version: 1, TimeoutToken: "tok-bad", Data: json.RawMessage(`{broken`),
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Insert(ctx, badRow); err != nil {
		t.Fatal(err)
	}
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "corrupt"}); err == nil {
			t.Fatal("expected json.Unmarshal error in HandleInboxEvent")
		}
		if _, err := runner.HandleTimeout(uctx, "pm3_err", "corrupt", "tok-bad"); err == nil {
			t.Fatal("expected json.Unmarshal error in HandleTimeout")
		}
		return nil
	})

	// 3. Handler, Compensation, Timeout, and Store error propagation branches!
	handlerErr = fmt.Errorf("handler boom")
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "c-err"}); !errors.Is(err, handlerErr) {
			t.Fatalf("expected handlerErr, got %v", err)
		}
		return nil
	})
	handlerErr = nil

	compErr = fmt.Errorf("comp boom")
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "c-comp-err"}); !errors.Is(err, compErr) {
			t.Fatalf("expected compErr, got %v", err)
		}
		return nil
	})
	compErr = nil

	// Valid row for timeout error & compensation error & store error checks.
	goodRow := processmanager.Instance{
		ID: "pmi_to", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ProcessType: "pm3_err", CorrelationID: "c-to", State: "init",
		Version: 1, TimeoutToken: "tok-ok", Data: json.RawMessage(`{"payload":{},"completed_steps":["s1"]}`),
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Insert(ctx, goodRow); err != nil {
		t.Fatal(err)
	}
	timeoutErr = fmt.Errorf("timeout boom")
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runner.HandleTimeout(uctx, "pm3_err", "c-to", "tok-ok"); !errors.Is(err, timeoutErr) {
			t.Fatalf("expected timeoutErr, got %v", err)
		}
		return nil
	})
	timeoutErr = nil

	compErr = fmt.Errorf("timeout comp boom")
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, err := runner.HandleTimeout(uctx, "pm3_err", "c-to", "tok-ok"); !errors.Is(err, compErr) {
			t.Fatalf("expected timeout compErr, got %v", err)
		}
		return nil
	})
	compErr = nil

	// Store errors on Get, Insert, Update.
	fs.getErr = errors.New("db get fail")
	if _, err := runner.Get(ctx, "pm3_err", "c-to"); !errors.Is(err, fs.getErr) {
		t.Fatalf("expected getErr, got %v", err)
	}
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "c-to"}); !errors.Is(err, fs.getErr) {
			t.Fatalf("expected getErr in HandleInboxEvent, got %v", err)
		}
		if _, err := runner.HandleTimeout(uctx, "pm3_err", "c-to", "tok-ok"); !errors.Is(err, fs.getErr) {
			t.Fatalf("expected getErr in HandleTimeout, got %v", err)
		}
		return nil
	})
	fs.getErr = nil

	fs.insertErr = errors.New("db insert fail")
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "c-new-ins"}); !errors.Is(err, fs.insertErr) {
			t.Fatalf("expected insertErr, got %v", err)
		}
		return nil
	})
	fs.insertErr = nil

	fs.updateErr = errors.New("db update fail")
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "c-to"}); !errors.Is(err, fs.updateErr) {
			t.Fatalf("expected updateErr in HandleInboxEvent, got %v", err)
		}
		if _, err := runner.HandleTimeout(uctx, "pm3_err", "c-to", "tok-ok"); !errors.Is(err, fs.updateErr) {
			t.Fatalf("expected updateErr in HandleTimeout, got %v", err)
		}
		return nil
	})
	fs.updateErr = nil

	// Also verify DecodeData on empty payload & Register invalid def.
	if err := runner.Register(processmanager.NewDefinition("", "")); !errors.Is(err, processmanager.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		return runner.HandleInboxEvent(uctx, distributed.Envelope{TenantID: "t1", Type: "go", CorrelationID: "ro"})
	}); !errors.Is(err, processmanager.ErrBoundary) {
		t.Fatalf("expected ErrBoundary in ReadOnly UOW, got %v", err)
	}
}
