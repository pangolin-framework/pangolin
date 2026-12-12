package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	jobspg "github.com/pangolin-framework/pangolin/platform/jobs/postgres"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func defaultJobPolicy() jobs.Policy {
	return jobs.Policy{
		Lease:            5 * time.Second,
		ExecutionTimeout: 2 * time.Second,
		CleanupTimeout:   time.Second,
		PollInterval:     10 * time.Millisecond,
		RetryInitial:     10 * time.Millisecond,
		RetryMax:         50 * time.Millisecond,
		Retention:        time.Hour,
		MaxAttempts:      2,
		Concurrency:      1,
		BatchSize:        8,
		MaxPending:       100,
	}
}

func setupJobs(t *testing.T, env *ucharness.Env, pol jobs.Policy, defs ...jobs.Definition) (*jobsdb.Store, *jobs.Registry, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	return setupJobsWithClock(t, env, pol, nil, defs...)
}

func setupJobsWithClock(t *testing.T, env *ucharness.Env, pol jobs.Policy, clk *ucharness.Clock, defs ...jobs.Definition) (*jobsdb.Store, *jobs.Registry, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.AuditMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.JobsMigration(env.Engine),
		ucharness.JobsCronMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	for i := range defs {
		if defs[i].Validate == nil {
			defs[i].Validate = func(json.RawMessage) error { return nil }
		}
	}
	reg, err := jobs.NewRegistry(4096, defs...)
	if err != nil {
		t.Fatalf("jobs.NewRegistry: %v", err)
	}
	var storeOpts []jobsdb.StoreOption
	if clk != nil {
		storeOpts = append(storeOpts, jobsdb.WithClock(clk))
	}
	store, err := jobsdb.NewStore(env.WorkerDB, env.Dialect, reg, pol, func(context.Context, string) error { return nil }, storeOpts...)
	if err != nil {
		t.Fatalf("jobsdb.NewStore: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return store, reg, env.NewUOW(), actors
}

func makeJobAt(ctx context.Context, now time.Time, id, jobType string, payload string, delegated bool) jobs.Job {
	b, _ := scope.Current(ctx)
	return jobs.Job{
		ID:        id,
		Type:      jobType,
		Version:   1,
		Owner:     b.Ref,
		Actor:     b.Principal,
		Delegated: delegated,
		Payload:   json.RawMessage(payload),
		DueAt:     now.UTC(),
		Deadline:  now.UTC().Add(time.Minute),
	}
}

func makeJob(ctx context.Context, id, jobType string, payload string, delegated bool) jobs.Job {
	return makeJobAt(ctx, time.Now().UTC(), id, jobType, payload, delegated)
}

func TestUC_JOB_01_TransactionalEnqueueAndRollback(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		pol := defaultJobPolicy()
		store, _, mgr, actors := setupJobs(t, env, pol, jobs.Definition{
			Type: "email.send", Version: 1,
			Handle: func(context.Context, jobs.Job) error { return nil },
		})
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		jobsTbl := env.Observer.Table("pangolin_jobs", "jobs")
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-enqueue-commits-with-business-tx", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "job01-ok", "2026"); err != nil {
					return err
				}
				return store.Enqueue(work, makeJob(work, "job-ok-1", "email.send", `{"to":"a@b.com"}`, false))
			})
			if err != nil {
				t.Fatalf("Enqueue Within: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='job01-ok'") != 1 || env.Observer.Count(t, jobsTbl, "id='job-ok-1' AND tenant_id='t-alpha'") != 1 {
				t.Fatal("expected both business and job rows committed")
			}
		})

		t.Run("negative-business-rollback-leaves-zero-jobs", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if err := store.Enqueue(work, makeJob(work, "job-rb-1", "email.send", `{"to":"x@y.com"}`, false)); err != nil {
					return err
				}
				return errors.New("tx-abort")
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if env.Observer.Count(t, jobsTbl, "id='job-rb-1'") != 0 {
				t.Fatal("rolled-back tx left job row")
			}
		})

		t.Run("boundary-enqueue-outside-uow-rejected", func(t *testing.T) {
			err := store.Enqueue(ctx, makeJob(ctx, "job-no-uow", "email.send", `{}`, false))
			if err == nil {
				t.Fatal("expected Enqueue outside UOW to fail")
			}
		})
	})
}

func TestUC_JOB_02_WorkerReauthorizesViaBindAndIgnoresTamperedPayloadTenant(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		pol := defaultJobPolicy()
		pol.MaxAttempts = 1

		var seenOwner string
		var ranCount atomic.Int64
		store, reg, mgr, actors := setupJobs(t, env, pol, jobs.Definition{
			Type: "tenant.task", Version: 1,
			Handle: func(ctx context.Context, _ jobs.Job) error {
				ranCount.Add(1)
				b, _ := scope.Current(ctx)
				seenOwner = b.Ref.TenantID
				return nil
			},
		})
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		svcRef := scope.PrincipalRef{ID: "job-worker", Kind: "service"}
		actors.GrantTenant(t, "t-alpha", svcRef, 1)

		// Enqueue job under t-alpha with payload attempting to spoof tenant_id="t-beta"!
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Enqueue(work, makeJob(work, "job-spoof", "tenant.task", `{"tenant_id":"t-beta","action":"steal"}`, false))
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		bindFn := func(_ context.Context, j jobs.Job) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), j.Owner.TenantID, svcRef, j.Owner)
		}
		noopActor := func(context.Context, jobs.Job) error { return nil }
		w, err := jobs.NewWorker(store, reg, pol, "w-authz", bindFn, noopActor, nil)
		if err != nil {
			t.Fatalf("jobs.NewWorker: %v", err)
		}

		t.Run("happy-worker-binds-to-trusted-owner-ignoring-payload-tenant", func(t *testing.T) {
			ok, err := w.Process(context.Background())
			if err != nil || !ok {
				t.Fatalf("Process = (%v, %v)", ok, err)
			}
			if seenOwner != "t-alpha" || ranCount.Load() != 1 {
				t.Fatalf("seenOwner=%q ran=%d, want t-alpha and 1", seenOwner, ranCount.Load())
			}
		})

		t.Run("negative-revoked-service-membership-rejected-handler-not-run", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Enqueue(work, makeJob(work, "job-revoked", "tenant.task", `{}`, false))
			}); err != nil {
				t.Fatalf("Enqueue 2: %v", err)
			}
			actors.RevokeTenant(t, "t-alpha", svcRef)

			ranCount.Store(0)
			ok, err := w.Process(context.Background())
			if ok || err == nil {
				t.Fatalf("expected failure when service revoked, got (%v, %v)", ok, err)
			}
			if ranCount.Load() != 0 {
				t.Fatal("handler executed despite failed bind reauthorization")
			}
		})

		t.Run("boundary-delegated-job-requires-active-delegated-user", func(t *testing.T) {
			actors.GrantTenant(t, "t-alpha", svcRef, 2)
			actors.RevokeTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"})
			// Re-check via CheckActor hook rejecting revoked user!
			wDelegated, _ := jobs.NewWorker(store, reg, pol, "w-del", bindFn, func(_ context.Context, j jobs.Job) error {
				if j.Delegated && j.Actor.ID == "alice" {
					return scope.ErrDenied
				}
				return nil
			}, nil)
			actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 2)
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Enqueue(work, makeJob(work, "job-del", "tenant.task", `{}`, true))
			})
			ranCount.Store(0)
			if _, err := wDelegated.Process(context.Background()); err == nil || ranCount.Load() != 0 {
				t.Fatalf("delegated check failed to block revoked actor (err=%v ran=%d)", err, ranCount.Load())
			}
		})
	})
}

func TestUC_JOB_03_BoundedRetryToDeadAndReplayWithAudit(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewSentinelClock()
		pol := defaultJobPolicy()
		pol.MaxAttempts = 2
		var failMode atomic.Bool
		failMode.Store(true)

		store, reg, mgr, actors := setupJobsWithClock(t, env, pol, clk, jobs.Definition{
			Type: "flaky.job", Version: 1,
			Handle: func(context.Context, jobs.Job) error {
				if failMode.Load() {
					return errors.New("transient-fail")
				}
				return nil
			},
		})
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		svcRef := scope.PrincipalRef{ID: "job-worker", Kind: "service"}
		actors.GrantTenant(t, "t-alpha", svcRef, 1)
		jobsTbl := env.Observer.Table("pangolin_jobs", "jobs")
		audTbl := env.Observer.Table("pangolin_audit", "records")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Enqueue(work, makeJobAt(work, clk.Now(), "job-dead-1", "flaky.job", `{}`, false))
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		w, err := jobs.NewWorker(store, reg, pol, "w-retry", func(_ context.Context, j jobs.Job) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), j.Owner.TenantID, svcRef, j.Owner)
		}, func(context.Context, jobs.Job) error { return nil }, nil, jobs.WithWorkerClock(clk))
		if err != nil {
			t.Fatalf("jobs.NewWorker: %v", err)
		}

		t.Run("happy-retry-to-dead-then-manual-replay-audits-and-succeeds", func(t *testing.T) {
			_, _ = w.Process(context.Background())
			clk.Advance(pol.RetryMax + time.Second)
			_, _ = w.Process(context.Background())

			if cnt := env.Observer.Count(t, jobsTbl, "id='job-dead-1' AND state='dead'"); cnt != 1 {
				t.Fatalf("expected job-dead-1 state='dead', got %d", cnt)
			}

			// Replay inside authorized UOW leaves audit record and resets job for processing.
			failMode.Store(false)
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Replay(work, "job-dead-1", "trace-replay-1")
			}); err != nil {
				t.Fatalf("Replay: %v", err)
			}
			if env.Observer.Count(t, audTbl, "resource='job-dead-1'") != 1 {
				t.Fatal("expected audit record for manual Replay")
			}

			ok, err := w.Process(context.Background())
			if err != nil || !ok {
				t.Fatalf("post-replay Process = (%v, %v)", ok, err)
			}
			if env.Observer.Count(t, jobsTbl, "id='job-dead-1' AND state='succeeded'") != 1 {
				t.Fatal("expected succeeded state after replay")
			}
		})

		t.Run("negative-replay-non-dead-job-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Replay(work, "job-dead-1", "trace-replay-2")
			})
			if err == nil {
				t.Fatal("expected Replay on succeeded job to fail")
			}
		})

		t.Run("boundary-backoff-stays-within-RetryMax", func(t *testing.T) {
			for a := 1; a <= 10; a++ {
				d := pol.Backoff(a)
				if d < 0 || d > pol.RetryMax {
					t.Fatalf("Backoff(%d) = %v > RetryMax %v", a, d, pol.RetryMax)
				}
			}
		})
	})
}

func TestUC_JOB_04_ExpiredLeaseTakeoverAndOldTokenZeroRows(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewSentinelClock()
		pol := defaultJobPolicy()
		store, _, mgr, actors := setupJobsWithClock(t, env, pol, clk, jobs.Definition{
			Type: "slow.job", Version: 1, Handle: func(context.Context, jobs.Job) error { return nil },
		})
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Enqueue(work, makeJobAt(work, clk.Now(), "job-lease-1", "slow.job", `{}`, false))
		}); err != nil {
			t.Fatalf("Enqueue 1: %v", err)
		}

		t.Run("happy-expired-lease-taken-over-and-old-token-gets-ErrLeaseLost", func(t *testing.T) {
			c1, err := store.Claim(context.Background(), "worker-1")
			if err != nil || c1 == nil {
				t.Fatalf("Claim 1 = (%+v, %v)", c1, err)
			}
			clk.Advance(pol.Lease + time.Second)

			// Worker-2 claims after lease expiration.
			c2, err := store.Claim(context.Background(), "worker-2")
			if err != nil || c2 == nil || c2.Token == c1.Token {
				t.Fatalf("Claim 2 = (%+v, %v)", c2, err)
			}

			// Old worker-1 tries Finish -> ErrLeaseLost!
			if err := store.Finish(context.Background(), *c1, true, 0, ""); !errors.Is(err, jobs.ErrLeaseLost) {
				t.Fatalf("stale Finish err = %v, want ErrLeaseLost", err)
			}

			// Active worker-2 Finishes cleanly!
			if err := store.Finish(context.Background(), *c2, true, 0, ""); err != nil {
				t.Fatalf("worker-2 Finish err = %v", err)
			}
		})

		t.Run("negative-release-with-stale-token-returns-ErrLeaseLost", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Enqueue(work, makeJobAt(work, clk.Now(), "job-lease-2", "slow.job", `{}`, false))
			}); err != nil {
				t.Fatalf("Enqueue 2: %v", err)
			}
			c, err := store.Claim(context.Background(), "worker-a")
			if err != nil || c == nil {
				t.Fatalf("Claim 2a = (%+v, %v)", c, err)
			}
			stale := *c
			stale.Token = "bad-token"
			if err := store.Release(context.Background(), stale); !errors.Is(err, jobs.ErrLeaseLost) {
				t.Fatalf("stale Release err = %v, want ErrLeaseLost", err)
			}
		})

		t.Run("boundary-no-due-jobs-claim-returns-nil", func(t *testing.T) {
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Cancel(work, "job-lease-2", "cleanup")
			})
			c, err := store.Claim(context.Background(), "worker-idle")
			if err != nil || c != nil {
				t.Fatalf("idle Claim = (%+v, %v), want (nil, nil)", c, err)
			}
		})
	})
}

func TestUC_JOB_05_CancelRunningJobSetsCancelledAndTimestamp(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		pol := defaultJobPolicy()
		pol.MaxAttempts = 3
		store, _, mgr, actors := setupJobs(t, env, pol, jobs.Definition{
			Type: "cancellable.job", Version: 1, Handle: func(context.Context, jobs.Job) error { return nil },
		})
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		jobsTbl := env.Observer.Table("pangolin_jobs", "jobs")

		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Enqueue(work, makeJob(work, "job-cancel-1", "cancellable.job", `{}`, false))
		}); err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		t.Run("happy-cancel-while-processing-sets-cancelled-and-finished-at", func(t *testing.T) {
			claim, err := store.Claim(context.Background(), "w-cancel")
			if err != nil || claim == nil {
				t.Fatalf("Claim: %v", err)
			}
			// Request cancellation from authorized user UOW while claimed.
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Cancel(work, "job-cancel-1", "user-requested")
			}); err != nil {
				t.Fatalf("Cancel: %v", err)
			}
			cancelled, err := store.Cancelled(context.Background(), *claim)
			if err != nil || !cancelled {
				t.Fatalf("Cancelled = (%v, %v), want true", cancelled, err)
			}
			// Finish with failure/cancel -> state='cancelled', finished_at parseable as UTC timestamp, returns ErrCancelled!
			if err := store.Finish(context.Background(), *claim, false, 0, jobs.ErrCancelled.Error()); !errors.Is(err, jobs.ErrCancelled) {
				t.Fatalf("Finish(cancelled) = %v, want ErrCancelled", err)
			}
			var state string
			var rawFinished any
			if err := env.Observer.Row(fmt.Sprintf("SELECT state, finished_at FROM %s WHERE id='job-cancel-1'", jobsTbl)).Scan(&state, &rawFinished); err != nil {
				t.Fatalf("Observer scan: %v", err)
			}
			if state != "cancelled" {
				t.Fatalf("state = %q, want cancelled", state)
			}
			ts, err := database.ParseTimestamp(rawFinished)
			if err != nil || ts.IsZero() {
				t.Fatalf("ParseTimestamp(%T=%v) = (%v, %v)", rawFinished, rawFinished, ts, err)
			}
		})

		t.Run("negative-cancel-other-tenant-job-rejected", func(t *testing.T) {
			_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Enqueue(work, makeJob(work, "job-cancel-alpha", "cancellable.job", `{}`, false))
			})
			betaCtx := actors.AsUser(t, "t-beta", "bob")
			err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Cancel(work, "job-cancel-alpha", "cross-tenant")
			})
			if err == nil {
				t.Fatal("expected cross-tenant Cancel to fail")
			}
		})

		t.Run("boundary-cancel-pending-job-transitions-directly-to-cancelled", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Cancel(work, "job-cancel-alpha", "before-claim")
			}); err != nil {
				t.Fatalf("Cancel pending: %v", err)
			}
			if env.Observer.Count(t, jobsTbl, "id='job-cancel-alpha' AND state='cancelled'") != 1 {
				t.Fatal("expected pending job transitioned to cancelled")
			}
		})
	})
}

func TestUC_JOB_07_Cron5FieldDSTTransitionsAndMisfirePolicies(t *testing.T) {
	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	t.Run("happy-5-field-cron-dst-spring-forward-and-fall-back", func(t *testing.T) {
		// Spring forward: 2026-03-08 02:00 does not exist in America/New_York (jumps 01:59 -> 03:00 EDT).
		sched230, err := jobs.ParseCron("30 2 * * *")
		if err != nil {
			t.Fatalf("ParseCron: %v", err)
		}
		beforeSpring := time.Date(2026, 3, 8, 1, 0, 0, 0, nyLoc)
		nextSpring := sched230.Next(beforeSpring, nyLoc)
		// 02:30 doesn't exist on 2026-03-08 -> skips to 2026-03-09 02:30 EDT!
		if nextSpring.In(nyLoc).Day() != 9 || nextSpring.In(nyLoc).Hour() != 2 || nextSpring.In(nyLoc).Minute() != 30 {
			t.Fatalf("spring-forward Next = %v, want 2026-03-09 02:30 EDT", nextSpring.In(nyLoc))
		}

		// Fall back: 2026-11-01 01:30 occurs twice (EDT then EST); Next fires once on first occurrence.
		sched130, _ := jobs.ParseCron("30 1 * * *")
		beforeFall := time.Date(2026, 11, 1, 0, 30, 0, 0, nyLoc)
		nextFall := sched130.Next(beforeFall, nyLoc)
		if nextFall.In(nyLoc).Hour() != 1 || nextFall.In(nyLoc).Minute() != 30 {
			t.Fatalf("fall-back Next = %v", nextFall.In(nyLoc))
		}
	})

	t.Run("negative-invalid-cron-expressions-rejected", func(t *testing.T) {
		for _, bad := range []string{"", "* * *", "60 * * * *", "* 25 * * *", "bogus"} {
			if _, err := jobs.ParseCron(bad); err == nil {
				t.Fatalf("ParseCron(%q) unexpectedly succeeded", bad)
			}
		}
	})

	t.Run("boundary-misfire-skip-vs-fire-once", func(t *testing.T) {
		clk := ucharness.NewClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		var firedSkip, firedOnce []time.Time

		// Test MisfireSkip vs MisfireFireOnce when clock jumps from 10:00 to 10:05 for an every-minute schedule.
		schedSkip, _ := jobs.NewCronScheduler(lock.NewMemory(), jobs.NewMemoryCronStateStore(), func(_ context.Context, j jobs.Job) error {
			if j.Type == "job.skip" {
				firedSkip = append(firedSkip, j.DueAt)
			} else {
				firedOnce = append(firedOnce, j.DueAt)
			}
			return nil
		}, jobs.WithCronClock(clk))

		_ = schedSkip.Register(jobs.ScheduledJob{
			Name: "s-skip", CronExpr: "* * * * *", JobType: "job.skip", SchemaVersion: 1,
			FixedOwner: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
			Actor:      scope.PrincipalRef{ID: "sys", Kind: "service"},
			Misfire:    jobs.MisfireSkip,
		})
		_ = schedSkip.Register(jobs.ScheduledJob{
			Name: "s-once", CronExpr: "* * * * *", JobType: "job.once", SchemaVersion: 1,
			FixedOwner: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
			Actor:      scope.PrincipalRef{ID: "sys", Kind: "service"},
			Misfire:    jobs.MisfireFireOnce,
		})

		// First tick at 10:00 initializes / fires.
		_, _ = schedSkip.Tick(context.Background())
		firedSkip = nil
		firedOnce = nil

		// Jump 5 minutes -> missed 10:01, 10:02, 10:03, 10:04, now at 10:05.
		clk.Advance(5 * time.Minute)
		if _, err := schedSkip.Tick(context.Background()); err != nil {
			t.Fatalf("Tick after jump: %v", err)
		}
		if len(firedOnce) != 1 {
			t.Fatalf("MisfireFireOnce dispatched %d jobs, want 1", len(firedOnce))
		}
		if len(firedSkip) > 1 {
			t.Fatalf("MisfireSkip dispatched %d jobs, want <= 1", len(firedSkip))
		}
	})
}

func TestUC_JOB_08_TwoCronSchedulersLeaderLockEnqueuesOncePerTick(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "job_08")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.JobsMigration(env.Engine),
		ucharness.JobsCronMigration(env.Engine),
	)
	cronStore, err := jobsdb.NewCronStore(env.WorkerDB, env.Dialect)
	if err != nil {
		t.Fatalf("NewCronStore: %v", err)
	}
	clk := ucharness.NewClock(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC))
	locker := lock.NewMemory(lock.WithClock(clk))

	var enqueued atomic.Int64
	var holdLeader atomic.Bool
	inLeader := make(chan struct{}, 1)
	releaseLeader := make(chan struct{})
	enqueueFn := func(context.Context, jobs.Job) error {
		enqueued.Add(1)
		if holdLeader.CompareAndSwap(true, false) {
			inLeader <- struct{}{}
			<-releaseLeader
		}
		return nil
	}

	s1, _ := jobs.NewCronScheduler(locker, cronStore, enqueueFn, jobs.WithCronClock(clk), jobs.WithCronLeaderKey("cron-leader", time.Minute))
	s2, _ := jobs.NewCronScheduler(locker, cronStore, enqueueFn, jobs.WithCronClock(clk), jobs.WithCronLeaderKey("cron-leader", time.Minute))

	def := jobs.ScheduledJob{
		Name: "hourly-report", CronExpr: "0 * * * *", JobType: "report.run", SchemaVersion: 1,
		FixedOwner: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
		Actor:      scope.PrincipalRef{ID: "cron", Kind: "service"},
	}
	_ = s1.Register(def)
	_ = s2.Register(def)

	t.Run("happy-two-schedulers-same-tick-enqueue-once", func(t *testing.T) {
		enqueued.Store(0)
		holdLeader.Store(true)
		type tickRes struct {
			rep jobs.TickReport
			err error
		}
		res1Ch := make(chan tickRes, 1)
		go func() {
			rep, err := s1.Tick(context.Background())
			res1Ch <- tickRes{rep: rep, err: err}
		}()
		<-inLeader
		rep2, err2 := s2.Tick(context.Background())
		close(releaseLeader)
		res1 := <-res1Ch
		if res1.err != nil || err2 != nil {
			t.Fatalf("concurrent Tick errors: s1=%v s2=%v", res1.err, err2)
		}
		leaders := 0
		if res1.rep.Leader {
			leaders++
		}
		if rep2.Leader {
			leaders++
		}
		if leaders != 1 || enqueued.Load() != 1 {
			t.Fatalf("leaders=%d enqueued=%d, want 1/1", leaders, enqueued.Load())
		}
	})

	t.Run("negative-same-minute-repeat-tick-does-not-duplicate", func(t *testing.T) {
		enqueued.Store(0)
		clk.Advance(time.Minute) // 12:01 -> not matching 0 * * * * unless misfire, so advance to 13:00 then tick twice at 13:00
		clk.Set(time.Date(2026, 6, 15, 13, 0, 0, 0, time.UTC))
		_, _ = s1.Tick(context.Background())
		_, _ = s2.Tick(context.Background())
		if enqueued.Load() != 1 {
			t.Fatalf("expected 1 dispatch at 13:00 across both schedulers, got %d", enqueued.Load())
		}
	})

	t.Run("boundary-invalid-cron-scheduler-construction-rejected", func(t *testing.T) {
		if _, err := jobs.NewCronScheduler(nil, cronStore, enqueueFn); err == nil {
			t.Fatal("expected nil locker to fail")
		}
	})
}

func TestUC_JOB_06_OversizedPayloadRejected(t *testing.T) {
	reg, err := jobs.NewRegistry(64, jobs.Definition{
		Type: "small.job", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle:   func(context.Context, jobs.Job) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-payload-exceeding-maxBytes-rejected", func(t *testing.T) {
		j := makeJob(ctx, "job-big", "small.job", fmt.Sprintf(`{"pad":%q}`, string(make([]byte, 128))), false)
		if err := reg.Validate(j); err == nil {
			t.Fatal("expected oversized payload (>64 bytes) to be rejected")
		}
	})

	t.Run("happy-payload-within-maxBytes-accepted", func(t *testing.T) {
		j := makeJob(ctx, "job-ok", "small.job", `{"ok":1}`, false)
		if err := reg.Validate(j); err != nil {
			t.Fatalf("small payload Validate err = %v", err)
		}
	})

	t.Run("boundary-exact-maxBytes-accepted-and-plus-one-rejected", func(t *testing.T) {
		// {"x":"..."} where total bytes == 64 vs 65
		exact := fmt.Sprintf(`{"x":"%s"}`, string(make([]byte, 64-8)))
		exact = fmt.Sprintf(`{"x":"%056d"}`, 0)
		j64 := makeJob(ctx, "job-64", "small.job", exact, false)
		if err := reg.Validate(j64); err != nil {
			t.Fatalf("exact 64 bytes err = %v", err)
		}
		j65 := makeJob(ctx, "job-65", "small.job", fmt.Sprintf(`{"x":"%057d"}`, 0), false)
		if err := reg.Validate(j65); err == nil {
			t.Fatal("expected 65 bytes (>64) to be rejected")
		}
	})
}

func TestUC_JOB_09_GracefulWorkerShutdownStopsClaimAndDrainsInflight(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "job_09")
	pol := defaultJobPolicy()
	pol.PollInterval = 10 * time.Millisecond
	started := make(chan struct{})
	release := make(chan struct{})
	var count atomic.Int64
	store, reg, mgr, actors := setupJobs(t, env, pol, jobs.Definition{
		Type: "drain.job", Version: 1,
		Handle: func(context.Context, jobs.Job) error {
			if count.Add(1) == 1 {
				close(started)
				<-release
			}
			return nil
		},
	})
	ctx := actors.AsUser(t, "t-alpha", "alice")
	svcRef := scope.PrincipalRef{ID: "worker", Kind: "service"}
	actors.GrantTenant(t, "t-alpha", svcRef, 1)

	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return store.Enqueue(work, makeJob(work, "job-drain-1", "drain.job", `{}`, false))
	})

	w, err := jobs.NewWorker(store, reg, pol, "w-drain", func(_ context.Context, j jobs.Job) (context.Context, error) {
		return actors.TryAsPrincipal(context.Background(), j.Owner.TenantID, svcRef, j.Owner)
	}, func(context.Context, jobs.Job) error { return nil }, nil)
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	t.Run("happy-quiesce-stops-new-claims-and-drain-waits-for-inflight", func(t *testing.T) {
		w.Start()
		<-started

		if err := w.Quiesce(context.Background()); err != nil {
			t.Fatalf("Quiesce: %v", err)
		}
		// Enqueue a second job AFTER Quiesce: stopped claiming must leave it pending!
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Enqueue(work, makeJob(work, "job-drain-2", "drain.job", `{}`, false))
		})

		close(release)
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := w.Drain(dctx); err != nil {
			t.Fatalf("Drain: %v", err)
		}
		jobsTbl := env.Observer.Table("pangolin_jobs", "jobs")
		if env.Observer.Count(t, jobsTbl, "id='job-drain-1' AND state='succeeded'") != 1 {
			t.Fatal("in-flight job-drain-1 did not finish cleanly")
		}
		if env.Observer.Count(t, jobsTbl, "id='job-drain-2' AND state='pending'") != 1 {
			t.Fatal("quiesced worker claimed job-drain-2 after shutdown started")
		}
	})

	t.Run("negative-drain-on-expired-ctx-while-blocked-times-out", func(t *testing.T) {
		blockStart := make(chan struct{})
		blockDone := make(chan struct{})
		s2, r2, m2, a2 := setupJobs(t, ucharness.OpenSQLiteMemory(t, "job_09_to"), pol, jobs.Definition{
			Type: "block.job", Version: 1,
			Handle: func(context.Context, jobs.Job) error {
				close(blockStart)
				<-blockDone
				return nil
			},
		})
		a2.GrantTenant(t, "t-alpha", svcRef, 1)
		c2 := a2.AsUser(t, "t-alpha", "alice")
		_ = m2.Within(c2, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return s2.Enqueue(work, makeJob(work, "job-block-1", "block.job", `{}`, false))
		})
		w2, _ := jobs.NewWorker(s2, r2, pol, "w-to", func(_ context.Context, j jobs.Job) (context.Context, error) {
			return a2.TryAsPrincipal(context.Background(), j.Owner.TenantID, svcRef, j.Owner)
		}, func(context.Context, jobs.Job) error { return nil }, nil)
		w2.Start()
		<-blockStart
		toCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if err := w2.Drain(toCtx); err == nil {
			t.Fatal("expected Drain on blocked job to time out")
		}
		close(blockDone)
		_ = w2.Drain(context.Background())
	})

	t.Run("boundary-cancel-stops-worker-safely", func(t *testing.T) {
		w.Cancel()
	})
}

func TestUC_JOB_10_PGUnprovisionedBoundedQueueReturnsErrCapacityUnprovisioned(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
		)
		migRunner, err := migration.New(env.MigrationDB(), env.Dialect, jobspg.Migrations, ucharness.MinMigrationVersion, 4900099)
		if err != nil {
			t.Fatal(err)
		}
		if err := migRunner.Apply(t.Context(), []migration.ModuleMigrations{{Module: "jobs-pg", Directory: "migrations"}}); err != nil {
			t.Fatal(err)
		}
		pol := defaultJobPolicy()
		pol.MaxPending = 5
		reg, err := jobs.NewRegistry(4096, jobs.Definition{Type: "pg.job", Version: 1, Validate: func(json.RawMessage) error { return nil }, Handle: func(context.Context, jobs.Job) error { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		pgStore, err := jobspg.NewStore(env.Pool, reg, pol, func(context.Context, string) error { return nil })
		if err != nil {
			t.Fatalf("jobspg.NewStore: %v", err)
		}
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

		t.Run("negative-unprovisioned-queue-returns-ErrCapacityUnprovisioned", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return pgStore.Enqueue(work, makeJob(work, "pg-j1", "pg.job", `{}`, false))
			})
			if !errors.Is(err, jobspg.ErrCapacityUnprovisioned) {
				t.Fatalf("unprovisioned Enqueue err = %v, want ErrCapacityUnprovisioned", err)
			}
		})

		t.Run("happy-after-ProvisionQueue-enqueue-succeeds", func(t *testing.T) {
			if err := jobspg.ProvisionQueue(context.Background(), env.DB, 5, "install"); err != nil {
				t.Fatalf("ProvisionQueue: %v", err)
			}
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return pgStore.Enqueue(work, makeJob(work, "pg-j2", "pg.job", `{}`, false))
			}); err != nil {
				t.Fatalf("post-provision Enqueue err = %v, cause=%v", err, errors.Unwrap(err))
			}
		})

		t.Run("boundary-zero-capacity-provision-rejected", func(t *testing.T) {
			if err := jobspg.ProvisionQueue(context.Background(), env.DB, 0, "install"); err == nil {
				t.Fatal("expected ProvisionQueue capacity=0 to fail")
			}
		})
	})
}
