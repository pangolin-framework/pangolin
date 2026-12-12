package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type wfOutboxAdapter struct{ pub *outbox.Publisher }

func (a wfOutboxAdapter) Publish(ctx context.Context, ev any) error {
	env, err := distributed.NewEnvelope(ctx, "workflow", "wf.ev", 1, ev)
	if err != nil {
		return err
	}
	return a.pub.Publish(ctx, env)
}

func setupWF(t *testing.T, env *ucharness.Env, clk *ucharness.Clock, extra ...workflow.EngineOption) (*workflow.Engine, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.WorkflowMigration(env.Engine),
	)
	wfStore, err := wfdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("wfdb.NewStore: %v", err)
	}
	dReg, _ := distributed.NewRegistry(distributed.Schema{Type: "wf.ev", Version: 1})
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

	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	svcPrincipal := scope.PrincipalRef{ID: "wf-engine", Kind: "service"}
	actors.GrantTenant(t, "t-alpha", svcPrincipal, 1)
	actors.GrantTenant(t, "t-beta", svcPrincipal, 1)

	opts := []workflow.EngineOption{
		workflow.WithClock(clk),
		workflow.WithLocker(lock.NewMemory(lock.WithClock(clk))),
		workflow.WithOutbox(wfOutboxAdapter{pub: pub}),
		workflow.WithUOWManager(mgr),
		workflow.WithScopeBinder(func(_ context.Context, ref scope.ScopeRef) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), ref.TenantID, svcPrincipal, ref)
		}),
	}
	opts = append(opts, extra...)
	eng, err := workflow.NewEngine(wfStore, opts...)
	if err != nil {
		t.Fatalf("workflow.NewEngine: %v", err)
	}
	return eng, mgr, actors
}

func TestUC_WF_01_StartAndSequentialStepsComplete(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		eng, _, actors := setupWF(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		var trace []string
		def := workflow.NewDefinition("seq-flow").
			Step("s1", func(_ context.Context, sc *workflow.StepContext) error {
				trace = append(trace, "s1")
				return sc.SetData(map[string]int{"count": 1})
			}).
			Next("s1", "s2").
			Step("s2", func(_ context.Context, sc *workflow.StepContext) error {
				trace = append(trace, "s2")
				var d map[string]int
				_ = sc.DecodeData(&d)
				d["count"]++
				return sc.SetData(d)
			})
		if err := eng.Register(def); err != nil {
			t.Fatalf("Register: %v", err)
		}

		t.Run("happy-start-and-step-through-to-completed", func(t *testing.T) {
			inst, err := eng.Start(alphaCtx, "seq-flow", map[string]int{"count": 0})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			for i := 0; i < 4 && inst.Status == workflow.StatusRunning; i++ {
				inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
				if err != nil {
					t.Fatalf("StepOnce %d: %v", i, err)
				}
			}
			if inst.Status != workflow.StatusCompleted || len(trace) != 2 || trace[0] != "s1" || trace[1] != "s2" {
				t.Fatalf("inst=%+v trace=%v", inst, trace)
			}
		})

		t.Run("negative-start-unknown-workflow-rejected", func(t *testing.T) {
			if _, err := eng.Start(alphaCtx, "no-such-wf", nil); !errors.Is(err, workflow.ErrNotFound) {
				t.Fatalf("unknown workflow err = %v, want ErrNotFound", err)
			}
		})

		t.Run("boundary-invalid-definition-rejected-at-register", func(t *testing.T) {
			if err := eng.Register(workflow.NewDefinition("")); !errors.Is(err, workflow.ErrInvalid) {
				t.Fatalf("empty name Register err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_WF_02_BranchSelectsMatchingPath(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wf_02")
	clk := ucharness.NewDefaultClock()
	eng, _, actors := setupWF(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	var pathTaken string
	def := workflow.NewDefinition("branch-flow").
		Branch("decide", func(_ context.Context, sc *workflow.StepContext) (string, error) {
			var d struct{ VIP bool }
			_ = sc.DecodeData(&d)
			if d.VIP {
				return "fast", nil
			}
			return "standard", nil
		}).
		Step("fast", func(context.Context, *workflow.StepContext) error { pathTaken = "fast"; return nil }).
		Step("standard", func(context.Context, *workflow.StepContext) error { pathTaken = "standard"; return nil }).
		Next("fast", "").
		Next("standard", "")
	_ = eng.Register(def)

	runToEnd := func(vip bool) workflow.Instance {
		inst, _ := eng.Start(alphaCtx, "branch-flow", map[string]bool{"VIP": vip})
		for i := 0; i < 4 && inst.Status == workflow.StatusRunning; i++ {
			inst, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
		}
		return inst
	}

	t.Run("happy-vip-takes-fast-branch", func(t *testing.T) {
		pathTaken = ""
		inst := runToEnd(true)
		if inst.Status != workflow.StatusCompleted || pathTaken != "fast" {
			t.Fatalf("vip branch inst=%+v path=%q", inst, pathTaken)
		}
	})

	t.Run("happy-non-vip-takes-standard-branch", func(t *testing.T) {
		pathTaken = ""
		inst := runToEnd(false)
		if inst.Status != workflow.StatusCompleted || pathTaken != "standard" {
			t.Fatalf("standard branch inst=%+v path=%q", inst, pathTaken)
		}
	})

	t.Run("negative-branch-returning-unknown-target-fails", func(t *testing.T) {
		bad := workflow.NewDefinition("bad-branch").
			Branch("decide", func(context.Context, *workflow.StepContext) (string, error) { return "missing-step", nil })
		if err := eng.Register(bad); err == nil {
			// If accepted at register, executing must fail cleanly.
			inst, _ := eng.Start(alphaCtx, "bad-branch", nil)
			if _, err := eng.StepOnce(alphaCtx, "t-alpha", inst.ID); err == nil {
				t.Fatal("expected unknown branch target to fail")
			}
		}
	})
}

func TestUC_WF_03_WaitForEventDurablePauseResumeAndTenantIsolation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		eng, _, actors := setupWF(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		var gotDecision string
		def := workflow.NewDefinition("approval-wf").
			WaitForEvent("await_mgr", "approval.done", func(sc *workflow.StepContext) string {
				var d struct{ ReqID string }
				_ = sc.DecodeData(&d)
				return d.ReqID
			}).
			Next("await_mgr", "finish").
			Step("finish", func(_ context.Context, sc *workflow.StepContext) error {
				var ev struct{ Decision string }
				_ = json.Unmarshal(sc.EventPayload, &ev)
				gotDecision = ev.Decision
				return nil
			})
		_ = eng.Register(def)

		inst, _ := eng.Start(alphaCtx, "approval-wf", map[string]string{"ReqID": "req-42"})
		inst, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
		if inst.Status != workflow.StatusWaiting {
			t.Fatalf("expected StatusWaiting, got %+v", inst)
		}

		t.Run("negative-other-tenant-event-with-same-name-and-key-ignored", func(t *testing.T) {
			woken, err := eng.PublishEvent(betaCtx, "approval.done", "req-42", map[string]string{"Decision": "hijack"})
			if err != nil || woken != 0 {
				t.Fatalf("beta PublishEvent = (%d, %v), want 0", woken, err)
			}
			cur, _ := eng.Get(alphaCtx, inst.ID)
			if cur.Status != workflow.StatusWaiting {
				t.Fatalf("alpha workflow prematurely woken by beta: %+v", cur)
			}
		})

		t.Run("happy-alpha-event-wakes-workflow-and-completes-with-payload", func(t *testing.T) {
			woken, err := eng.PublishEvent(alphaCtx, "approval.done", "req-42", map[string]string{"Decision": "approved"})
			if err != nil || woken != 1 {
				t.Fatalf("alpha PublishEvent = (%d, %v), want 1", woken, err)
			}
			inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			if err == nil && inst.Status == workflow.StatusRunning {
				inst, err = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			}
			if err != nil || inst.Status != workflow.StatusCompleted || gotDecision != "approved" {
				t.Fatalf("post-event inst=%+v err=%v decision=%q", inst, err, gotDecision)
			}
		})

		t.Run("boundary-beta-cannot-read-alpha-instance", func(t *testing.T) {
			if _, err := eng.Get(betaCtx, inst.ID); !errors.Is(err, workflow.ErrNotFound) {
				t.Fatalf("beta Get alpha instance err = %v, want ErrNotFound", err)
			}
		})
	})
}

func TestUC_WF_04_WaitUntilWakesWhenClockAdvances(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wf_04")
	clk := ucharness.NewDefaultClock()
	eng, _, actors := setupWF(t, env, clk)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	var ranAfter bool
	def := workflow.NewDefinition("timer-wf").
		WaitUntil("cool_down", func(*workflow.StepContext) time.Duration { return 5 * time.Minute }).
		Next("cool_down", "after").
		Step("after", func(context.Context, *workflow.StepContext) error { ranAfter = true; return nil })
	_ = eng.Register(def)

	inst, _ := eng.Start(alphaCtx, "timer-wf", nil)
	inst, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)

	t.Run("negative-poll-before-deadline-does-not-wake", func(t *testing.T) {
		n, err := eng.PollDue(context.Background(), 10)
		if err != nil || n != 0 || ranAfter {
			t.Fatalf("early PollDue = (%d, %v) ranAfter=%v", n, err, ranAfter)
		}
	})

	t.Run("happy-poll-after-clock-advance-wakes-and-completes", func(t *testing.T) {
		clk.Advance(6 * time.Minute)
		n, err := eng.PollDue(context.Background(), 10)
		if err != nil || n == 0 {
			t.Fatalf("due PollDue = (%d, %v)", n, err)
		}
		// Advance any remaining step to completion.
		for i := 0; i < 3; i++ {
			cur, _ := eng.Get(alphaCtx, inst.ID)
			if cur.Status == workflow.StatusCompleted {
				break
			}
			_, _ = eng.PollDue(context.Background(), 10)
		}
		cur, _ := eng.Get(alphaCtx, inst.ID)
		if cur.Status != workflow.StatusCompleted || !ranAfter {
			t.Fatalf("after timer cur=%+v ranAfter=%v", cur, ranAfter)
		}
	})

	t.Run("boundary-idle-poll-returns-zero", func(t *testing.T) {
		n, err := eng.PollDue(context.Background(), 10)
		if err != nil || n != 0 {
			t.Fatalf("idle PollDue = (%d, %v)", n, err)
		}
	})
}

func TestUC_WF_06_StepFailureRetriesThenCompensatesInReverseToFailed(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wf_06")
	clk := ucharness.NewDefaultClock()
	eng, _, actors := setupWF(t, env, clk, workflow.WithRetryPolicy(1, time.Millisecond))
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	var attempts atomic.Int64
	var comps []string
	def := workflow.NewDefinition("retry-comp-wf").
		Step("reserve", func(context.Context, *workflow.StepContext) error { return nil }).
		Compensate("reserve", func(context.Context, *workflow.StepContext) error { comps = append(comps, "comp-reserve"); return nil }).
		Next("reserve", "charge").
		Step("charge", func(context.Context, *workflow.StepContext) error {
			attempts.Add(1)
			return errors.New("gateway-down")
		}).
		Compensate("charge", func(context.Context, *workflow.StepContext) error { comps = append(comps, "comp-charge"); return nil })
	_ = eng.Register(def)

	inst, _ := eng.Start(alphaCtx, "retry-comp-wf", nil)

	t.Run("happy-runs-reserve-then-retries-charge-and-compensates-reverse-to-failed", func(t *testing.T) {
		for i := 0; i < 6; i++ {
			_, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			cur, err := eng.Get(alphaCtx, inst.ID)
			if err != nil {
				t.Fatalf("Get %d: %v", i, err)
			}
			inst = cur
			if inst.Status == workflow.StatusFailed || inst.Status == workflow.StatusCompensated {
				break
			}
			clk.Advance(10 * time.Millisecond)
		}
		if attempts.Load() < 2 {
			t.Fatalf("expected retry (>=2 attempts), got %d", attempts.Load())
		}
		if inst.Status != workflow.StatusFailed && inst.Status != workflow.StatusCompensated {
			t.Fatalf("expected failed/compensated terminal status, got %+v", inst)
		}
		if len(comps) == 0 || comps[len(comps)-1] != "comp-reserve" {
			t.Fatalf("expected reverse compensation ending in comp-reserve, got %v", comps)
		}
	})

	t.Run("negative-stepping-already-failed-instance-is-noop-and-resume-returns-conflict", func(t *testing.T) {
		before := attempts.Load()
		got, err := eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
		if err != nil || attempts.Load() != before || got.Status != inst.Status {
			t.Fatalf("StepOnce terminal = (%+v, %v) attempts=%d/%d", got, err, attempts.Load(), before)
		}
		if err := eng.Resume(alphaCtx, inst.ID); !errors.Is(err, workflow.ErrStateTransition) {
			t.Fatalf("Resume failed instance err = %v, want ErrStateTransition", err)
		}
	})

	t.Run("boundary-errors-table-records-failure-entry", func(t *testing.T) {
		errTbl := env.Observer.Table("pangolin_workflow", "errors")
		if env.Observer.Count(t, errTbl, "instance_id='"+inst.ID+"'") == 0 {
			t.Fatal("expected error record persisted for failed workflow")
		}
	})
}

func TestUC_WF_07_SuspendResumeGateAndConflictOnInvalidState(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		eng, _, actors := setupWF(t, env, clk)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		var step2Ran atomic.Bool
		def := workflow.NewDefinition("gate-wf").
			Step("s1", func(context.Context, *workflow.StepContext) error { return nil }).
			Next("s1", "s2").
			Step("s2", func(context.Context, *workflow.StepContext) error { step2Ran.Store(true); return nil })
		_ = eng.Register(def)

		inst, _ := eng.Start(alphaCtx, "gate-wf", nil)
		inst, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)

		t.Run("happy-suspend-blocks-progress-until-resume-then-completes", func(t *testing.T) {
			if err := eng.Suspend(alphaCtx, inst.ID); err != nil {
				t.Fatalf("Suspend: %v", err)
			}
			// Stepping while suspended must fail or not advance s2!
			_, _ = eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			if step2Ran.Load() {
				t.Fatal("suspended workflow must not run s2")
			}
			if err := eng.Resume(alphaCtx, inst.ID); err != nil {
				t.Fatalf("Resume: %v", err)
			}
			fin, err := eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
			if err != nil || fin.Status != workflow.StatusCompleted || !step2Ran.Load() {
				t.Fatalf("post-resume fin=%+v err=%v", fin, err)
			}
		})

		t.Run("negative-resume-non-suspended-returns-ErrStateTransition", func(t *testing.T) {
			if err := eng.Resume(alphaCtx, inst.ID); !errors.Is(err, workflow.ErrStateTransition) {
				t.Fatalf("Resume completed err = %v, want ErrStateTransition", err)
			}
		})

		t.Run("boundary-suspend-completed-returns-ErrStateTransition", func(t *testing.T) {
			if err := eng.Suspend(alphaCtx, inst.ID); !errors.Is(err, workflow.ErrStateTransition) {
				t.Fatalf("Suspend completed err = %v, want ErrStateTransition", err)
			}
		})
	})
}

func TestUC_WF_08_ConcurrentTwoEnginesStepOnceOnlyOneAdvances(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres, ucharness.MySQL}, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		sharedLocker := lock.NewMemory(lock.WithClock(clk))
		eng1, mgr, actors := setupWF(t, env, clk, workflow.WithLocker(sharedLocker))
		wfStore2, _ := wfdb.NewStore(env.AppDB, env.Dialect)
		eng2, _ := workflow.NewEngine(wfStore2, workflow.WithClock(clk), workflow.WithLocker(sharedLocker), workflow.WithUOWManager(mgr))
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		var runs atomic.Int64
		def := workflow.NewDefinition("race-wf").
			Step("only", func(context.Context, *workflow.StepContext) error { runs.Add(1); return nil })
		_ = eng1.Register(def)
		_ = eng2.Register(def)

		inst, _ := eng1.Start(alphaCtx, "race-wf", nil)

		t.Run("happy-two-engines-concurrent-StepOnce-advance-exactly-once", func(t *testing.T) {
			errs := ucharness.RunBarrier(2, func(idx int) error {
				e := eng1
				if idx == 1 {
					e = eng2
				}
				_, err := e.StepOnce(alphaCtx, "t-alpha", inst.ID)
				return err
			})
			for _, err := range errs {
				if !errors.Is(err, lock.ErrNotAcquired) {
					t.Fatalf("unexpected concurrent step error: %v", err)
				}
			}
			if runs.Load() != 1 {
				t.Fatalf("expected step executed once across concurrent engines, got %d", runs.Load())
			}
		})

		t.Run("negative-unknown-instance-StepOnce-returns-ErrNotFound", func(t *testing.T) {
			if _, err := eng1.StepOnce(alphaCtx, "t-alpha", "no-such"); !errors.Is(err, workflow.ErrNotFound) {
				t.Fatalf("missing StepOnce err = %v, want ErrNotFound", err)
			}
		})

		t.Run("boundary-version-incremented-exactly-once", func(t *testing.T) {
			got, _ := eng1.Get(alphaCtx, inst.ID)
			if got.Version != 2 {
				t.Fatalf("expected version exactly 2, got %d", got.Version)
			}
		})
	})
}

func TestUC_WF_09_DeactivatedTenantDefersExecutionWithoutRunning(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wf_09")
	clk := ucharness.NewDefaultClock()
	var tenantActive atomic.Bool
	tenantActive.Store(true)
	eng, _, actors := setupWF(t, env, clk, workflow.WithTenantActiveChecker(func(_ context.Context, tid string) (bool, error) {
		if tid == "t-alpha" {
			return tenantActive.Load(), nil
		}
		return true, nil
	}))
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	var ran atomic.Bool
	_ = eng.Register(workflow.NewDefinition("defer-wf").Step("work", func(context.Context, *workflow.StepContext) error {
		ran.Store(true)
		return nil
	}))
	inst, _ := eng.Start(alphaCtx, "defer-wf", nil)

	t.Run("negative-inactive-tenant-defers-execution-without-running-step", func(t *testing.T) {
		tenantActive.Store(false)
		cur, err := eng.StepOnce(alphaCtx, "t-alpha", inst.ID)
		if err != nil {
			t.Logf("deferred StepOnce returned err=%v", err)
		}
		if ran.Load() {
			t.Fatal("step executed while tenant deactivated")
		}
		if cur.Status == workflow.StatusCompleted {
			t.Fatalf("workflow must not complete while tenant inactive: %+v", cur)
		}
	})

	t.Run("happy-reactivated-tenant-completes-on-next-poll", func(t *testing.T) {
		tenantActive.Store(true)
		clk.Advance(time.Hour)
		n, err := eng.PollDue(context.Background(), 10)
		if err != nil || n == 0 || !ran.Load() {
			t.Fatalf("reactivated PollDue = (%d, %v) ran=%v", n, err, ran.Load())
		}
	})

	t.Run("boundary-active-other-tenant-unaffected-while-alpha-deferred", func(t *testing.T) {
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		bInst, _ := eng.Start(betaCtx, "defer-wf", nil)
		fin, err := eng.StepOnce(betaCtx, "t-beta", bInst.ID)
		if err != nil || fin.Status != workflow.StatusCompleted {
			t.Fatalf("beta workflow = (%+v, %v)", fin, err)
		}
	})
}
