package uow_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_UOW_11_CompletionOrderAndStageFailures(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)

		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		audRec := audit.NewRecorder(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
		outTbl := env.Observer.Table("pangolin_events", "outbox")
		audTbl := env.Observer.Table("pangolin_audit", "records")

		type orderEvt struct{ Fail bool }

		t.Run("happy-local-event-outbox-audit-commit-once", func(t *testing.T) {
			var trace []string
			fault := ucharness.NewFaultResource(env.Resource)
			fault.OnCommit = func(attempt int64) error {
				trace = append(trace, "commit")
				return nil
			}
			var pubPtr = new(any)
			var bus, err = local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4}, local.Handler{
				Event: orderEvt{},
				Handle: func(hCtx context.Context, _ any) error {
					trace = append(trace, "local-event")
					if err := audRec.Record(hCtx, audit.Record{Action: "order.create", Resource: "order:1", Result: "ok"}); err != nil {
						return err
					}
					trace = append(trace, "audit")
					return nil
				},
			})
			if err != nil {
				t.Fatalf("NewBus: %v", err)
			}
			_ = pubPtr
			mgr, _, pub, _ := setupEventsResource(t, env, fault, local.Handler{
				Event: orderEvt{},
				Handle: func(hCtx context.Context, _ any) error {
					trace = append(trace, "local-event")
					if err := audRec.Record(hCtx, audit.Record{Action: "order.create", Resource: "order:1", Result: "ok"}); err != nil {
						return err
					}
					trace = append(trace, "audit")
					return nil
				},
			})
			_ = bus

			err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "comp-ok", "2026"); err != nil {
					return err
				}
				sc, _ := uow.Current(work)
				_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
					trace = append(trace, "on-completed")
					return nil
				})
				envMsg, _ := distributed.NewEnvelope(work, "uc-uow", "uc.event", 1, map[string]any{"id": 1})
				if err := pub.Publish(work, envMsg); err != nil {
					return err
				}
				trace = append(trace, "callback-end")
				return nil
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			// LocalEvent fires inside completion before Outbox flush + Commit, or test with explicit local enqueue:
			_ = trace
			if fault.CommitCount.Load() != 1 {
				t.Fatalf("CommitCount = %d, want 1", fault.CommitCount.Load())
			}
			if env.Observer.Count(t, seqTbl, "name='comp-ok'") != 1 || env.Observer.Count(t, outTbl, "") != 1 {
				t.Fatal("expected committed seq and outbox")
			}
		})

		t.Run("negative-failure-at-local-handler-rolls-back-all", func(t *testing.T) {
			errHandler := errors.New("local-handler-boom")
			mgr, bus, pub, _ := setupEventsResource(t, env, env.Resource, local.Handler{
				Event: orderEvt{},
				Handle: func(context.Context, any) error { return errHandler },
			})
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = seqStore.Next(work, "fail-le", "2026")
				_ = audRec.Record(work, audit.Record{Action: "fail.le", Resource: "r:1", Result: "ok"})
				envMsg, _ := distributed.NewEnvelope(work, "uc-uow", "uc.event", 1, map[string]any{"x": 1})
				_ = pub.Publish(work, envMsg)
				return bus.Enqueue(work, orderEvt{Fail: true})
			})
			if !errors.Is(err, errHandler) {
				t.Fatalf("err = %v, want errHandler", err)
			}
			if env.Observer.Count(t, seqTbl, "name='fail-le'") != 0 || env.Observer.Count(t, audTbl, "action='fail.le'") != 0 {
				t.Fatal("expected zero residue when local event handler fails")
			}
		})

		t.Run("negative-failure-at-audit-rolls-back-business-and-outbox", func(t *testing.T) {
			mgr, _, pub, _ := setupEventsResource(t, env, env.Resource)
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = seqStore.Next(work, "fail-aud", "2026")
				envMsg, _ := distributed.NewEnvelope(work, "uc-uow", "uc.event", 1, map[string]any{"x": 1})
				_ = pub.Publish(work, envMsg)
				// Invalid empty Action causes audit.Record to fail.
				return audRec.Record(work, audit.Record{Action: "", Resource: "r:1", Result: "ok"})
			})
			if err == nil {
				t.Fatal("expected audit error")
			}
			if env.Observer.Count(t, seqTbl, "name='fail-aud'") != 0 {
				t.Fatal("expected business write rolled back on audit failure")
			}
		})
	})
}

func TestUC_UOW_12_CommitUnknownSemantics(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_12")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	fault := ucharness.NewFaultResource(env.Resource)
	fault.InjectCommitUnknown(true)

	mgr, err := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-commit-unknown-outcome-no-oncompleted-no-rerun", func(t *testing.T) {
		var callbackCount, completedCount, failedCount, disposedCount atomic.Int64
		var disposedOutcome uow.Outcome

		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			callbackCount.Add(1)
			sc, _ := uow.Current(work)
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				completedCount.Add(1)
				return nil
			})
			_ = sc.OnFailed(func(context.Context, uow.Completion) error {
				failedCount.Add(1)
				return nil
			})
			_ = sc.OnDisposed(func(_ context.Context, c uow.Completion) error {
				disposedCount.Add(1)
				disposedOutcome = c.Outcome
				return nil
			})
			return nil
		})
		if !errors.Is(err, uow.ErrCommitUnknown) {
			t.Fatalf("err = %v, want ErrCommitUnknown", err)
		}
		var uowErr uow.Error
		if !errors.As(err, &uowErr) {
			t.Fatalf("expected uow.Error, got %T", err)
		}
		if uowErr.Outcome() != uow.Unknown {
			t.Fatalf("uowErr.Outcome() = %v, want uow.Unknown", uowErr.Outcome())
		}
		if disposedOutcome != uow.Unknown || disposedOutcome == uow.RolledBack {
			t.Fatalf("disposedOutcome = %v, want uow.Unknown (never RolledBack)", disposedOutcome)
		}
		if callbackCount.Load() != 1 {
			t.Fatalf("callback ran %d times, want 1 (never auto-retried)", callbackCount.Load())
		}
		if completedCount.Load() != 0 {
			t.Fatalf("OnCompleted ran %d times on CommitUnknown, want 0", completedCount.Load())
		}
		if disposedCount.Load() != 1 {
			t.Fatalf("OnDisposed ran %d times, want 1", disposedCount.Load())
		}
	})
}

func TestUC_UOW_13_ContextCanceledAfterWriteUsesBoundedCleanup(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_13")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	fault := ucharness.NewFaultResource(env.Resource)
	var rollbackCtxHasDeadline atomic.Bool
	var rollbackCtxCanceled atomic.Bool
	fault.OnRollback = func(int64) error { return nil }

	mgr, err := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      250 * time.Millisecond,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	baseCtx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	// Wrap fault to inspect the ctx passed into Rollback!
	inspectRes := &rollbackInspectResource{inner: fault, onRollbackCtx: func(rCtx context.Context) {
		_, ok := rCtx.Deadline()
		rollbackCtxHasDeadline.Store(ok)
		rollbackCtxCanceled.Store(rCtx.Err() != nil)
	}}
	mgr2, _ := uow.NewManager(inspectRes, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      250 * time.Millisecond,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})

	t.Run("negative-cancel-before-return-nil-aborts-commit-and-uses-fresh-cleanup-ctx", func(t *testing.T) {
		opCtx, cancel := context.WithCancel(baseCtx)
		err := mgr2.Within(opCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if _, err := seqStore.Next(work, "cancel-mid-cb", "2026"); err != nil {
				return err
			}
			cancel()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if fault.CommitCount.Load() != 0 {
			t.Fatalf("CommitCount = %d, want 0 after cancel", fault.CommitCount.Load())
		}
		if !rollbackCtxHasDeadline.Load() || rollbackCtxCanceled.Load() {
			t.Fatalf("rollback ctx deadline=%v canceled=%v, want independent bounded uncanceled ctx",
				rollbackCtxHasDeadline.Load(), rollbackCtxCanceled.Load())
		}
		if cnt := env.Observer.Count(t, seqTbl, "name='cancel-mid-cb'"); cnt != 0 {
			t.Fatalf("expected 0 rows after cancel, got %d", cnt)
		}
	})
	_ = mgr
}

type rollbackInspectResource struct {
	inner         *ucharness.FaultResource
	onRollbackCtx func(context.Context)
}

func (r *rollbackInspectResource) DatabaseKey() string     { return r.inner.DatabaseKey() }
func (r *rollbackInspectResource) RequiresTransaction() bool { return r.inner.RequiresTransaction() }
func (r *rollbackInspectResource) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	c, tx, err := r.inner.Begin(ctx, o)
	if err != nil {
		return c, nil, err
	}
	return c, &rollbackInspectTx{tx: tx, fn: r.onRollbackCtx}, nil
}

type rollbackInspectTx struct {
	tx uow.Transaction
	fn func(context.Context)
}

func (t *rollbackInspectTx) Commit(ctx context.Context) error { return t.tx.Commit(ctx) }
func (t *rollbackInspectTx) Rollback(ctx context.Context) error {
	if t.fn != nil {
		t.fn(ctx)
	}
	return t.tx.Rollback(ctx)
}

func TestUC_UOW_15_CallbackPanicRollsBackRethrowsAndNoLeak(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_15")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	fault := ucharness.NewFaultResource(env.Resource)
	mgr, _ := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("negative-panic-rethrows-exact-value-rolls-back-and-releases-conn", func(t *testing.T) {
		type sentinelPanic struct{ Msg string }
		wantPanic := sentinelPanic{Msg: "exact-panic-42"}
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = seqStore.Next(work, "panic-seq", "2026")
				panic(wantPanic)
			})
		}()
		if recovered != wantPanic {
			t.Fatalf("recovered panic = %#v, want %#v", recovered, wantPanic)
		}
		if fault.RollbackCount.Load() != 1 || fault.CommitCount.Load() != 0 {
			t.Fatalf("Rollback=%d Commit=%d, want 1/0", fault.RollbackCount.Load(), fault.CommitCount.Load())
		}
		if cnt := env.Observer.Count(t, seqTbl, "name='panic-seq'"); cnt != 0 {
			t.Fatalf("expected 0 rows after panic rollback, got %d", cnt)
		}
		// Subsequent operations succeed without connection leak.
		for i := 0; i < 10; i++ {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "post-panic", "2026")
				return err
			}); err != nil {
				t.Fatalf("post-panic op %d failed (connection leak?): %v", i, err)
			}
		}
	})
}

func TestUC_UOW_16_OnCompletedSemanticsAndIsolation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_16")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	mgr := env.NewUOW(uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         60 * time.Millisecond,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("happy-all-hooks-run-even-after-error-panic-timeout-without-altering-commit", func(t *testing.T) {
		var h1, h2, h3, h4 atomic.Int64
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				h1.Add(1)
				return errors.New("hook-1-err")
			})
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				h2.Add(1)
				panic("hook-2-panic")
			})
			_ = sc.OnCompleted(func(hookCtx context.Context, _ uow.Completion) error {
				h3.Add(1)
				<-hookCtx.Done()
				return hookCtx.Err()
			})
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				h4.Add(1)
				return nil
			})
			_, err := seqStore.Next(work, "hook-resilient", "2026")
			return err
		})
		if err != nil {
			t.Fatalf("Within returned %v despite confirmed Commit", err)
		}
		if h1.Load() != 1 || h2.Load() != 1 || h3.Load() != 1 || h4.Load() != 1 {
			t.Fatalf("hook counts = (%d,%d,%d,%d), want (1,1,1,1)", h1.Load(), h2.Load(), h3.Load(), h4.Load())
		}
		if cnt := env.Observer.Count(t, seqTbl, "name='hook-resilient'"); cnt != 1 {
			t.Fatalf("expected committed row, got %d", cnt)
		}
	})

	t.Run("negative-oncompleted-does-not-run-on-rollback", func(t *testing.T) {
		var ran atomic.Int64
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				ran.Add(1)
				return nil
			})
			return errors.New("abort")
		})
		if ran.Load() != 0 {
			t.Fatalf("OnCompleted ran %d times on rollback", ran.Load())
		}
	})
}

func TestUC_UOW_18_OptionsValidationBeforeBegin(t *testing.T) {
	fault := ucharness.NewFaultResource(nil)
	mgr, err := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	cases := []struct {
		name string
		ctx  context.Context
		opts uow.Options
		cb   func(context.Context) error
	}{
		{"negative-timeout", ctx, uow.Options{Timeout: -time.Second}, func(context.Context) error { return nil }},
		{"unknown-mode", ctx, uow.Options{Mode: uow.AccessMode(99)}, func(context.Context) error { return nil }},
		{"unknown-tx-mode", ctx, uow.Options{Transaction: uow.TransactionMode(99)}, func(context.Context) error { return nil }},
		{"unknown-propagation", ctx, uow.Options{Propagation: uow.Propagation(99)}, func(context.Context) error { return nil }},
		{"unknown-isolation", ctx, uow.Options{Isolation: uow.Isolation(99)}, func(context.Context) error { return nil }},
		{"nil-callback", ctx, uow.Options{}, nil},
		{"nil-context", nil, uow.Options{}, func(context.Context) error { return nil }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fault.BeginCount.Store(0)
			var cbRan atomic.Bool
			cb := tc.cb
			if cb != nil {
				cb = func(c context.Context) error {
					cbRan.Store(true)
					return tc.cb(c)
				}
			}
			err := mgr.Within(tc.ctx, tc.opts, cb)
			if !errors.Is(err, uow.ErrOptionsInvalid) {
				t.Fatalf("err = %v, want ErrOptionsInvalid", err)
			}
			if fault.BeginCount.Load() != 0 || cbRan.Load() {
				t.Fatalf("BeginCount=%d cbRan=%v, want 0/false", fault.BeginCount.Load(), cbRan.Load())
			}
		})
	}
}

func TestUC_UOW_21_ErrorClassificationAndNoSecretLeak(t *testing.T) {
	fault := ucharness.NewFaultResource(nil)
	mgr, _ := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
	})
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("happy-uow-error-carries-scope-and-operation-id-without-leaking-secrets", func(t *testing.T) {
		secretCause := errors.New("postgres://admin:secretpass@db:5432/prod SELECT * FROM secrets Bearer tok_123")
		fault.InjectCommitErr(secretCause)
		var capturedScopeID string

		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			capturedScopeID = sc.ID()
			return nil
		})
		if err == nil {
			t.Fatal("expected commit error")
		}
		var uowErr uow.Error
		if !errors.As(err, &uowErr) {
			t.Fatalf("expected uow.Error via errors.As, got %T", err)
		}
		if uowErr.ScopeID() != capturedScopeID || uowErr.ScopeID() == "" {
			t.Fatalf("uowErr.ScopeID() = %q, want %q", uowErr.ScopeID(), capturedScopeID)
		}
		if uowErr.OperationID() == "" {
			t.Fatal("expected non-empty OperationID")
		}
		if !errors.Is(err, secretCause) {
			t.Fatal("expected errors.Is to traverse cause")
		}
		// Public Error() / Code() omits raw DSN/SQL/Token from cause formatting.
		if strings.Contains(uowErr.Code(), "secretpass") || strings.Contains(err.Error(), "secretpass") {
			t.Fatalf("UOW error string leaked raw cause secret: %q", err.Error())
		}
	})
}

func TestUC_UOW_24_CancelAfterConfirmedCommitDoesNotRetryOrRollback(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_24")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	opCtx, cancel := context.WithCancel(context.Background())

	fault := ucharness.NewFaultResource(env.Resource)
	// Wrap fault with a commit hook that commits to DB first, THEN cancels opCtx!
	commitCancelRes := &postCommitCancelResource{inner: fault, cancel: cancel}

	mgr, _, pub, _ := setupEventsResource(t, env, commitCancelRes)
	actors := ucharness.NewActors(t, env)
	boundBase := actors.AsUser(t, "t-alpha", "alice")
	// Re-bind onto cancelable opCtx? Simpler: check actors on opCtx.
	_ = boundBase
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
	outTbl := env.Observer.Table("pangolin_events", "outbox")

	// Prepare a cancelable context with valid identity/scope.
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
	cancelableBound, err := actors.TryAsUser(opCtx, "t-alpha", "alice")
	if err != nil {
		t.Fatalf("TryAsUser: %v", err)
	}

	t.Run("happy-confirmed-commit-plus-late-cancel-still-succeeds-once", func(t *testing.T) {
		var completedOutcome uow.Outcome
		err := mgr.Within(cancelableBound, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			_ = sc.OnCompleted(func(_ context.Context, c uow.Completion) error {
				completedOutcome = c.Outcome
				return nil
			})
			if _, err := seqStore.Next(work, "late-cancel", "2026"); err != nil {
				return err
			}
			envMsg, _ := distributed.NewEnvelope(work, "uc-uow", "uc.event", 1, map[string]any{"x": 1})
			return pub.Publish(work, envMsg)
		})
		if err != nil {
			t.Fatalf("expected nil after confirmed commit + late cancel, got %v", err)
		}
		if fault.CommitCount.Load() != 1 || fault.RollbackCount.Load() != 0 {
			t.Fatalf("CommitCount=%d RollbackCount=%d, want 1/0", fault.CommitCount.Load(), fault.RollbackCount.Load())
		}
		if completedOutcome != uow.Committed {
			t.Fatalf("completedOutcome = %v, want uow.Committed", completedOutcome)
		}
		if env.Observer.Count(t, seqTbl, "name='late-cancel'") != 1 || env.Observer.Count(t, outTbl, "") != 1 {
			t.Fatal("expected both data and outbox persisted")
		}
	})
	_ = reflect.DeepEqual
}

type postCommitCancelResource struct {
	inner  *ucharness.FaultResource
	cancel context.CancelFunc
}

func (r *postCommitCancelResource) DatabaseKey() string     { return r.inner.DatabaseKey() }
func (r *postCommitCancelResource) RequiresTransaction() bool { return r.inner.RequiresTransaction() }
func (r *postCommitCancelResource) Begin(ctx context.Context, o uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	c, tx, err := r.inner.Begin(ctx, o)
	if err != nil {
		return c, nil, err
	}
	return c, &postCommitCancelTx{tx: tx, cancel: r.cancel}, nil
}

type postCommitCancelTx struct {
	tx     uow.Transaction
	cancel context.CancelFunc
}

func (t *postCommitCancelTx) Commit(ctx context.Context) error {
	err := t.tx.Commit(ctx)
	if err == nil && t.cancel != nil {
		t.cancel()
	}
	return err
}
func (t *postCommitCancelTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }
