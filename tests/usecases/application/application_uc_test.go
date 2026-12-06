package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_APPL_01_CommandReadWriteAndQueryReadOnly(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		seqStore := sequence.NewStore(env.Dialect)
		tbl := env.Observer.Table("pangolin_sequence", "sequences")

		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		t.Run("happy-command-writes-and-commits-with-tenant-isolation", func(t *testing.T) {
			var gotVal int64
			err := application.Command(alphaCtx, mgr, func(work context.Context) error {
				n, err := seqStore.Next(work, "Inv-1", "2026")
				if err != nil {
					return err
				}
				gotVal = n
				return nil
			})
			if err != nil {
				t.Fatalf("Command: %v", err)
			}
			if gotVal != 1 {
				t.Fatalf("got seq %d, want 1", gotVal)
			}

			// Independent Observer confirms persistence and tenant isolation.
			p1, p2 := env.Observer.Placeholder(1), env.Observer.Placeholder(2)
			if cnt := env.Observer.Count(t, tbl, fmt.Sprintf("tenant_id=%s AND name=%s", p1, p2), "t-alpha", "Inv-1"); cnt != 1 {
				t.Fatalf("expected 1 row for t-alpha/Inv-1, got %d", cnt)
			}
			if cnt := env.Observer.Count(t, tbl, fmt.Sprintf("tenant_id=%s AND name=%s", p1, p2), "t-beta", "Inv-1"); cnt != 0 {
				t.Fatalf("unexpected cross-tenant row in t-beta: %d", cnt)
			}
			if cnt := env.Observer.Count(t, tbl, fmt.Sprintf("tenant_id=%s AND name=%s", p1, p2), "T-ALPHA", "Inv-1"); cnt != 0 {
				t.Fatalf("unexpected case-folded tenant row in T-ALPHA: %d", cnt)
			}

			// Write same resource ID in t-beta independently.
			if err := application.Command(betaCtx, mgr, func(work context.Context) error {
				n, err := seqStore.Next(work, "Inv-1", "2026")
				if err != nil {
					return err
				}
				if n != 1 {
					return fmt.Errorf("expected beta sequence 1, got %d", n)
				}
				return nil
			}); err != nil {
				t.Fatalf("beta Command: %v", err)
			}
		})

		t.Run("negative-write-inside-query-rejected-with-zero-residue", func(t *testing.T) {
			p1, p2, p3 := env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3)
			err := application.Query(alphaCtx, mgr, func(work context.Context) error {
				exec, err := database.Current(work)
				if err != nil {
					return err
				}
				_, err = exec.Exec(work, fmt.Sprintf("INSERT INTO %s (tenant_id, name, period, value) VALUES (%s, %s, %s, 1)", tbl, p1, p2, p3), "t-alpha", "inv-1", "2026")
				return err
			})
			if !errors.Is(err, uow.ErrReadOnly) {
				t.Fatalf("write inside Query err = %v, want ErrReadOnly", err)
			}
			if cnt := env.Observer.Count(t, tbl, fmt.Sprintf("tenant_id=%s AND name=%s", env.Observer.Placeholder(1), env.Observer.Placeholder(2)), "t-alpha", "inv-1"); cnt != 0 {
				t.Fatalf("rejected Query write left %d rows", cnt)
			}
		})

		t.Run("boundary-command-callback-error-rolls-back-cleanly", func(t *testing.T) {
			errBoom := errors.New("business-abort")
			err := application.Command(alphaCtx, mgr, func(work context.Context) error {
				if _, err := seqStore.Next(work, "aborted-seq", "2026"); err != nil {
					return err
				}
				return errBoom
			})
			if !errors.Is(err, errBoom) {
				t.Fatalf("Command err = %v, want errors.Is errBoom", err)
			}
			p1 := env.Observer.Placeholder(1)
			if cnt := env.Observer.Count(t, tbl, fmt.Sprintf("name=%s", p1), "aborted-seq"); cnt != 0 {
				t.Fatalf("rolled-back Command left %d rows", cnt)
			}
		})
	})
}

type stubAuthorizer struct {
	allow bool
}

func (a stubAuthorizer) Authorize(_ context.Context, _ string) error {
	if a.allow {
		return nil
	}
	return scope.ErrDenied
}

func TestUC_APPL_02_AuthorizedCommandDeniedZeroBegin(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "appl_02")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	fault := ucharness.NewFaultResource(env.Resource)
	mgr, err := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	tbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("negative-entry-denied-skips-begin-and-callback", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var callbackRan atomic.Bool
		err := application.AuthorizedCommand(ctx, mgr, stubAuthorizer{allow: false}, "orders.create", nil, func(work context.Context) error {
			callbackRan.Store(true)
			_, err := seqStore.Next(work, "denied-seq", "2026")
			return err
		})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("AuthorizedCommand err = %v, want scope.ErrDenied (PERMISSION_DENIED)", err)
		}
		if callbackRan.Load() {
			t.Fatal("callback ran despite entry denial")
		}
		if fault.BeginCount.Load() != 0 {
			t.Fatalf("BeginCount = %d, want 0 when entry authorization fails", fault.BeginCount.Load())
		}
		if cnt := env.Observer.Count(t, tbl, "name='denied-seq'"); cnt != 0 {
			t.Fatalf("expected 0 rows on denied command, got %d", cnt)
		}
	})

	t.Run("happy-entry-and-resource-policy-allow-commits", func(t *testing.T) {
		fault.BeginCount.Store(0)
		err := application.AuthorizedCommand(ctx, mgr, stubAuthorizer{allow: true}, "orders.create", func(context.Context) error {
			return nil
		}, func(work context.Context) error {
			_, err := seqStore.Next(work, "allowed-seq", "2026")
			return err
		})
		if err != nil {
			t.Fatalf("AuthorizedCommand: %v", err)
		}
		if fault.BeginCount.Load() != 1 {
			t.Fatalf("BeginCount = %d, want 1", fault.BeginCount.Load())
		}
		if cnt := env.Observer.Count(t, tbl, "name='allowed-seq'"); cnt != 1 {
			t.Fatalf("expected 1 row, got %d", cnt)
		}
	})

	t.Run("boundary-resource-policy-denial-rolls-back", func(t *testing.T) {
		var callbackRan atomic.Bool
		err := application.AuthorizedCommand(ctx, mgr, stubAuthorizer{allow: true}, "orders.create", func(context.Context) error {
			return scope.ErrDenied
		}, func(work context.Context) error {
			callbackRan.Store(true)
			_, err := seqStore.Next(work, "res-denied-seq", "2026")
			return err
		})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("err = %v, want scope.ErrDenied", err)
		}
		if callbackRan.Load() {
			t.Fatal("callback ran despite ResourcePolicy denial")
		}
		if cnt := env.Observer.Count(t, tbl, "name='res-denied-seq'"); cnt != 0 {
			t.Fatalf("expected 0 rows, got %d", cnt)
		}
	})
}

func TestUC_APPL_03_CommandResultCommitFailureReturnsZeroResult(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "appl_03")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	fault := ucharness.NewFaultResource(env.Resource)
	mgr, err := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	tbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("negative-commit-failure-returns-zero-and-no-persisted-data", func(t *testing.T) {
		errCommitFail := errors.New("disk-full-on-commit")
		fault.InjectCommitErr(errCommitFail)

		res, err := application.CommandResult(ctx, mgr, func(work context.Context) (string, error) {
			n, err := seqStore.Next(work, "commit-fail-seq", "2026")
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("SO-%d", n), nil
		})
		if !errors.Is(err, errCommitFail) {
			t.Fatalf("CommandResult err = %v, want errors.Is errCommitFail", err)
		}
		if res != "" {
			t.Fatalf("CommandResult returned %q on commit failure, want zero value", res)
		}
		if cnt := env.Observer.Count(t, tbl, "name='commit-fail-seq'"); cnt != 0 {
			t.Fatalf("expected 0 rows after commit failure, got %d", cnt)
		}
	})

	t.Run("boundary-commit-unknown-returns-zero-value", func(t *testing.T) {
		fault.InjectCommitUnknown(true)
		res, err := application.CommandResult(ctx, mgr, func(work context.Context) (int64, error) {
			return 42, nil
		})
		if !errors.Is(err, uow.ErrCommitUnknown) {
			t.Fatalf("err = %v, want ErrCommitUnknown", err)
		}
		if res != 0 {
			t.Fatalf("CommandResult returned %d on CommitUnknown, want 0", res)
		}
	})

	t.Run("happy-commit-success-returns-result", func(t *testing.T) {
		fault.InjectCommitErr(nil)
		res, err := application.CommandResult(ctx, mgr, func(work context.Context) (string, error) {
			n, err := seqStore.Next(work, "commit-ok-seq", "2026")
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("SO-%d", n), nil
		})
		if err != nil || res != "SO-1" {
			t.Fatalf("CommandResult = (%q, %v), want (SO-1, nil)", res, err)
		}
	})
}

func TestUC_APPL_04_RunnerCommandSpecIdempotency(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		seqStore := sequence.NewStore(env.Dialect)

		idemStore, err := idempotency.New(idempotency.Config{
			MaxKeyBytes:  128,
			MaxBodyBytes: 4096,
			RetryWindow:  time.Minute,
			Retention:    time.Hour,
			Dialect:      env.Dialect,
			Protect:      func(b []byte) ([]byte, error) { return b, nil },
			Unprotect:    func(b []byte) ([]byte, error) { return b, nil },
		}, func(ctx context.Context, perm string) error {
			return actors.Registry.Authorize(ctx, perm)
		})
		if err != nil {
			t.Fatalf("idempotency.New: %v", err)
		}

		runner, err := application.NewRunner(mgr, actors.Registry, idemStore)
		if err != nil {
			t.Fatalf("application.NewRunner: %v", err)
		}

		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "alice")

		type orderOut struct {
			OrderNo string `json:"order_no"`
		}

		var execCount atomic.Int64
		specAlpha := application.CommandSpec{
			IdempotencyOp:  "orders.create",
			IdempotencyKey: "Inv-1",
			Fingerprint:    []byte(`{"item":"book","qty":1}`),
		}

		t.Run("happy-first-execution-and-replay-once", func(t *testing.T) {
			out1, err := application.RunCommand(alphaCtx, runner, specAlpha, func(work context.Context) (orderOut, error) {
				execCount.Add(1)
				n, err := seqStore.Next(work, "order-seq", "2026")
				if err != nil {
					return orderOut{}, err
				}
				return orderOut{OrderNo: fmt.Sprintf("ORD-%d", n)}, nil
			})
			if err != nil {
				t.Fatalf("first RunCommand: %v", err)
			}
			if out1.OrderNo != "ORD-1" || execCount.Load() != 1 {
				t.Fatalf("first out=%+v execCount=%d", out1, execCount.Load())
			}

			// Replay with same key & payload returns saved result without re-executing work.
			out2, err := application.RunCommand(alphaCtx, runner, specAlpha, func(work context.Context) (orderOut, error) {
				execCount.Add(1)
				return orderOut{OrderNo: "SHOULD-NOT-RUN"}, nil
			})
			if err != nil {
				t.Fatalf("replay RunCommand: %v", err)
			}
			if out2.OrderNo != "ORD-1" || execCount.Load() != 1 {
				t.Fatalf("replay out=%+v execCount=%d, want ORD-1 and execCount=1", out2, execCount.Load())
			}

			// Independent Observer verifies sequence only incremented once and idempotency record persisted.
			seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
			p1 := env.Observer.Placeholder(1)
			var val int64
			if err := env.Observer.Row(fmt.Sprintf("SELECT value FROM %s WHERE tenant_id=%s AND name='order-seq'", seqTbl, p1), "t-alpha").Scan(&val); err != nil {
				t.Fatalf("Observer scan seq: %v", err)
			}
			if val != 1 {
				t.Fatalf("sequence value = %d, want 1", val)
			}

			idemTbl := env.Observer.Table("pangolin_idempotency", "results")
			keyCol := env.Dialect.Identifier("key")
			if cnt := env.Observer.Count(t, idemTbl, fmt.Sprintf("tenant_id=%s AND %s=%s", p1, keyCol, env.Observer.Placeholder(2)), "t-alpha", "Inv-1"); cnt != 1 {
				t.Fatalf("expected 1 idempotency row for t-alpha/Inv-1, got %d", cnt)
			}

			// Cross-tenant isolation: t-beta with same key executes independently.
			outBeta, err := application.RunCommand(betaCtx, runner, specAlpha, func(work context.Context) (orderOut, error) {
				n, err := seqStore.Next(work, "order-seq", "2026")
				if err != nil {
					return orderOut{}, err
				}
				return orderOut{OrderNo: fmt.Sprintf("BETA-%d", n)}, nil
			})
			if err != nil || outBeta.OrderNo != "BETA-1" {
				t.Fatalf("beta RunCommand = (%+v, %v), want BETA-1", outBeta, err)
			}
		})

		t.Run("negative-same-key-different-payload-returns-conflict", func(t *testing.T) {
			conflictSpec := specAlpha
			conflictSpec.Fingerprint = []byte(`{"item":"book","qty":99}`)
			out, err := application.RunCommand(alphaCtx, runner, conflictSpec, func(work context.Context) (orderOut, error) {
				execCount.Add(1)
				return orderOut{OrderNo: "BAD"}, nil
			})
			if !errors.Is(err, idempotency.ErrConflict) {
				t.Fatalf("conflict RunCommand err = %v, want idempotency.ErrConflict", err)
			}
			if out.OrderNo != "" || execCount.Load() != 1 {
				t.Fatalf("expected zero out and execCount=1, got out=%+v execCount=%d", out, execCount.Load())
			}
		})

		t.Run("boundary-missing-idempotency-executor-fails-closed", func(t *testing.T) {
			bareRunner, err := application.NewRunner(mgr, actors.Registry, nil)
			if err != nil {
				t.Fatalf("NewRunner(nil idem): %v", err)
			}
			_, err = application.RunCommand(alphaCtx, bareRunner, specAlpha, func(work context.Context) (orderOut, error) {
				return orderOut{OrderNo: "NEVER"}, nil
			})
			if err == nil {
				t.Fatal("expected RunCommand with idempotency spec and nil IdempotencyExecutor to fail closed")
			}
		})

		_ = json.Marshal
	})
}

func TestUC_APPL_05_CallbackPanicRollsBackAndRepanicsSameValue(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("negative-command-panic-rolls-back-db-and-repanics-same-value", func(t *testing.T) {
			type sentinelPanic struct{ Code int }
			boom := sentinelPanic{Code: 777}
			var caught any
			func() {
				defer func() { caught = recover() }()
				_ = application.Command(ctx, mgr, func(work context.Context) error {
					if _, err := seqStore.Next(work, "appl-panic", "2026"); err != nil {
						return err
					}
					panic(boom)
				})
			}()
			if caught != boom {
				t.Fatalf("recovered panic = %v, want %v", caught, boom)
			}
			if env.Observer.Count(t, seqTbl, "name='appl-panic'") != 0 {
				t.Fatal("panicking command leaked DB row")
			}
		})

		t.Run("happy-normal-command-commits-cleanly", func(t *testing.T) {
			if err := application.Command(ctx, mgr, func(work context.Context) error {
				_, err := seqStore.Next(work, "appl-ok-05", "2026")
				return err
			}); err != nil {
				t.Fatalf("Command: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='appl-ok-05'") != 1 {
				t.Fatal("expected committed row")
			}
		})

		t.Run("boundary-query-panic-also-repanics-without-mutating", func(t *testing.T) {
			var caught any
			func() {
				defer func() { caught = recover() }()
				_ = application.Query(ctx, mgr, func(context.Context) error {
					panic("query-boom")
				})
			}()
			if caught != "query-boom" {
				t.Fatalf("query panic = %v, want 'query-boom'", caught)
			}
		})
	})
}
