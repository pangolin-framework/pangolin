package processmanager_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type p1OutboxAdapter struct {
	pub *outbox.Publisher
}

func (a p1OutboxAdapter) Publish(ctx context.Context, ev any) error {
	env, err := distributed.NewEnvelope(ctx, "processmanager", "pm.cmd", 1, ev)
	if err != nil {
		return err
	}
	return a.pub.Publish(ctx, env)
}

type p1JobsTimeoutAdapter struct {
	mgr   uow.UnitOfWorkManager
	store *jobsdb.Store
}

func (a *p1JobsTimeoutAdapter) ScheduleTimeout(ctx context.Context, j jobs.Job) error {
	return a.store.Enqueue(ctx, j)
}

func (a *p1JobsTimeoutAdapter) CancelTimeout(ctx context.Context, jobID string) error {
	return a.mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return a.store.Cancel(txCtx, jobID, "pm-cancel")
	})
}

func TestUC_PM_05_CorrelatorErrorRejected(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "pm_05")
	clk := ucharness.NewDefaultClock()
	runner, mgr, actors, _ := setupPM(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	errCorrelator := errors.New("correlator extraction failed")
	def := processmanager.NewDefinition("corr.saga", "init").
		CorrelateBy("corr.ev", func(ev distributed.Envelope) (string, error) {
			var p struct {
				Fail   bool   `json:"fail"`
				CorrID string `json:"corr_id"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				return "", err
			}
			if p.Fail {
				return "", errCorrelator
			}
			return p.CorrID, nil
		}).
		OnStartEvent("corr.ev", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
			sc.SetState("started")
			return sc.Publish(map[string]string{"cmd": "started", "id": sc.CorrelationID()})
		})
	if err := runner.Register(def); err != nil {
		t.Fatalf("Register: %v", err)
	}

	pmTbl := env.Observer.Table("pangolin_processmanager", "instances")
	obxTbl := env.Observer.Table("pangolin_events", "outbox")

	t.Run("negative-correlator-error-aborts-without-instance-or-outbox", func(t *testing.T) {
		ev := makePMInboxEnv(alphaCtx, "ev-corr-err", "corr.ev", "")
		ev.Payload = json.RawMessage(`{"fail":true}`)
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, ev)
		})
		if !errors.Is(err, errCorrelator) {
			t.Fatalf("HandleInboxEvent err = %v, want %v", err, errCorrelator)
		}
		if env.Observer.Count(t, pmTbl, "tenant_id='t-alpha'") != 0 || env.Observer.Count(t, obxTbl, "tenant_id='t-alpha'") != 0 {
			t.Fatal("failed correlator persisted instance or outbox row")
		}
	})

	t.Run("happy-valid-correlator-creates-instance-and-outbox", func(t *testing.T) {
		ev := makePMInboxEnv(alphaCtx, "ev-corr-ok", "corr.ev", "corr-101")
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, ev)
		}); err != nil {
			t.Fatalf("HandleInboxEvent: %v", err)
		}
		inst, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) {
			return runner.Get(c, "corr.saga", "corr-101")
		})
		if err != nil || inst.State != "started" {
			t.Fatalf("Get = (%+v, %v)", inst, err)
		}
	})

	t.Run("boundary-correlator-returning-empty-id-rejected-with-ErrInvalid", func(t *testing.T) {
		ev := makePMInboxEnv(alphaCtx, "ev-corr-empty", "corr.ev", "")
		ev.Payload = json.RawMessage(`{"corr_id":"   "}`)
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return runner.HandleInboxEvent(work, ev)
		})
		if !errors.Is(err, processmanager.ErrInvalid) {
			t.Fatalf("empty correlation ID err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_PM_07_TimeoutWithRealJobsDatabaseStore(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.JobsMigration(env.Engine),
			ucharness.ProcessManagerMigration(env.Engine),
		)

		pmStore, err := pmdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatalf("pmdb.NewStore: %v", err)
		}
		dReg, _ := distributed.NewRegistry(distributed.Schema{Type: "pm.cmd", Version: 1})
		evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
			Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second, MaxAttempts: 3,
		})
		pub, _ := outbox.NewPublisher(dReg, evStore)

		res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, err := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})
		if err != nil {
			t.Fatalf("uow.NewManager: %v", err)
		}

		// Set runner clock slightly in the past so scheduled timeouts are immediately due for Worker.Process.
		pastNow := time.Now().UTC().Add(-time.Minute)
		schedAdapter := &p1JobsTimeoutAdapter{mgr: mgr}
		runner, err := processmanager.NewRunner(pmStore,
			processmanager.WithClock(clock.Func(func() time.Time { return pastNow })),
			processmanager.WithOutbox(p1OutboxAdapter{pub: pub}),
			processmanager.WithTimeoutScheduler(schedAdapter),
		)
		if err != nil {
			t.Fatalf("processmanager.NewRunner: %v", err)
		}

		timeoutJobDef := runner.TimeoutJobDefinition(mgr)
		jobsReg, err := jobs.NewRegistry(64*1024, timeoutJobDef)
		if err != nil {
			t.Fatalf("jobs.NewRegistry: %v", err)
		}
		jobPolicy := jobs.Policy{
			Lease:            10 * time.Second,
			ExecutionTimeout: 5 * time.Second,
			CleanupTimeout:   2 * time.Second,
			PollInterval:     50 * time.Millisecond,
			RetryInitial:     50 * time.Millisecond,
			RetryMax:         time.Second,
			Retention:        time.Hour,
			MaxAttempts:      3,
			Concurrency:      1,
			BatchSize:        1,
			MaxPending:       100,
		}
		jobsStore, err := jobsdb.NewStore(env.WorkerDB, env.Dialect, jobsReg, jobPolicy, func(context.Context, string) error { return nil })
		if err != nil {
			t.Fatalf("jobsdb.NewStore: %v", err)
		}
		schedAdapter.store = jobsStore

		actors := ucharness.NewActors(t, env)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "pm-worker", Kind: "service"}, 1)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		worker, err := jobs.NewWorker(jobsStore, jobsReg, jobPolicy, "pm-timeout-worker", func(ctx context.Context, j jobs.Job) (context.Context, error) {
			return actors.TryAsPrincipal(ctx, j.Owner.TenantID, scope.PrincipalRef{ID: "pm-worker", Kind: "service"}, j.Owner)
		}, func(context.Context, jobs.Job) error { return nil }, nil)
		if err != nil {
			t.Fatalf("jobs.NewWorker: %v", err)
		}

		var compLog []string
		var timeoutLog []string
		def := processmanager.NewDefinition("realjob.saga", "init").
			CorrelateBy("rj.start", corrFromPayload).
			CorrelateBy("rj.paid", corrFromPayload).
			OnStartEvent("rj.start", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.RecordStep("hold")
				sc.SetState("awaiting_payment")
				_, err := sc.ScheduleTimeout(10 * time.Millisecond)
				return err
			}).
			OnEvent("rj.paid", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.SetState("completed")
				sc.Complete()
				return nil
			}).
			OnTimeout(func(_ context.Context, sc *processmanager.SagaContext) error {
				timeoutLog = append(timeoutLog, sc.CorrelationID())
				sc.SetState("timed_out")
				sc.TriggerCompensation("timeout_fired")
				return nil
			}).
			Compensate("hold", func(_ context.Context, sc *processmanager.SagaContext) error {
				compLog = append(compLog, "release:"+sc.CorrelationID())
				return nil
			})
		if err := runner.Register(def); err != nil {
			t.Fatalf("Register: %v", err)
		}

		jobsTbl := env.Observer.Table("pangolin_jobs", "jobs")

		t.Run("happy-timeout-enqueued-claimed-and-executed-by-real-jobs-worker", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, makePMInboxEnv(alphaCtx, "ev-rj-1", "rj.start", "ord-real-1"))
			}); err != nil {
				t.Fatalf("HandleInboxEvent start: %v", err)
			}
			instBefore, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "realjob.saga", "ord-real-1")
			})
			if err != nil || instBefore.TimeoutToken == "" {
				t.Fatalf("Get before timeout = (%+v, %v)", instBefore, err)
			}

			p1 := env.Observer.Placeholder(1)
			if cnt := env.Observer.Count(t, jobsTbl, "id="+p1+" AND state='pending'", instBefore.TimeoutToken); cnt != 1 {
				t.Fatalf("expected 1 pending job for %s, got %d", instBefore.TimeoutToken, cnt)
			}

			processed, err := worker.Process(context.Background())
			if err != nil || !processed {
				t.Fatalf("worker.Process = (processed=%v, err=%v)", processed, err)
			}

			if cnt := env.Observer.Count(t, jobsTbl, "id="+p1+" AND state='succeeded'", instBefore.TimeoutToken); cnt != 1 {
				t.Fatalf("expected job %s state='succeeded', got count=%d", instBefore.TimeoutToken, cnt)
			}
			instAfter, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "realjob.saga", "ord-real-1")
			})
			if err != nil || instAfter.State != "timed_out" || !instAfter.Failed || !instAfter.Completed || instAfter.TimeoutToken != "" {
				t.Fatalf("saga after timeout = (%+v, %v)", instAfter, err)
			}
			if len(timeoutLog) != 1 || len(compLog) != 1 || compLog[0] != "release:ord-real-1" {
				t.Fatalf("timeoutLog=%v compLog=%v", timeoutLog, compLog)
			}
		})

		t.Run("negative-completed-saga-cancels-pending-timeout-job-in-store", func(t *testing.T) {
			beforeCount := len(timeoutLog)
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, makePMInboxEnv(alphaCtx, "ev-rj-2", "rj.start", "ord-real-2"))
			}); err != nil {
				t.Fatalf("start ord-real-2: %v", err)
			}
			instStarted, _ := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (processmanager.Instance, error) {
				return runner.Get(c, "realjob.saga", "ord-real-2")
			})
			tok := instStarted.TimeoutToken

			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return runner.HandleInboxEvent(work, makePMInboxEnv(alphaCtx, "ev-rj-2-paid", "rj.paid", "ord-real-2"))
			}); err != nil {
				t.Fatalf("complete ord-real-2: %v", err)
			}

			// Claim/Process on cancelled job must not execute OnTimeout!
			_, _ = worker.Process(context.Background())
			if len(timeoutLog) != beforeCount {
				t.Fatalf("cancelled job unexpectedly triggered OnTimeout: timeoutLog=%v", timeoutLog)
			}
			p1 := env.Observer.Placeholder(1)
			if cnt := env.Observer.Count(t, jobsTbl, "id="+p1+" AND state='cancelled'", tok); cnt != 1 {
				t.Fatalf("expected job %s state='cancelled', got count=%d", tok, cnt)
			}
		})

		t.Run("boundary-mismatched-job-id-rejected-by-timeout-job-definition", func(t *testing.T) {
			badPayload, _ := json.Marshal(processmanager.TimeoutPayload{
				ProcessType:   "realjob.saga",
				CorrelationID: "ord-real-1",
				JobID:         "job-a",
			})
			err := timeoutJobDef.Handle(alphaCtx, jobs.Job{
				ID:      "job-b",
				Payload: badPayload,
			})
			if !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("mismatched job_id err = %v, want scope.ErrDenied", err)
			}
		})
	})
}
