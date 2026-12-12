package uow_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupEventsResource(t *testing.T, env *ucharness.Env, base uow.Resource, handlers ...local.Handler) (uow.UnitOfWorkManager, *local.Bus, *outbox.Publisher, *eventsdb.Store) {
	t.Helper()
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 32, MaxDispatchDepth: 8}, handlers...)
	if err != nil {
		t.Fatalf("local.NewBus: %v", err)
	}
	reg, err := distributed.NewRegistry(distributed.Schema{Type: "uc.event", Version: 1})
	if err != nil {
		t.Fatalf("distributed.NewRegistry: %v", err)
	}
	pol := outbox.Policy{
		Lease:        5 * time.Second,
		SendTimeout:  2 * time.Second,
		RetryInitial: 50 * time.Millisecond,
		RetryMax:     time.Second,
		MaxAttempts:  3,
	}
	evStore, err := eventsdb.NewStore(env.WorkerDB, env.Dialect, pol)
	if err != nil {
		t.Fatalf("eventsdb.NewStore: %v", err)
	}
	pub, err := outbox.NewPublisher(reg, evStore)
	if err != nil {
		t.Fatalf("outbox.NewPublisher: %v", err)
	}
	res := &eventsdb.Resource{
		Base:      base,
		Local:     bus,
		Publisher: pub,
	}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    iso,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	return mgr, bus, pub, evStore
}

func TestUC_UOW_01_RequiredNestingSingleTxAndRollback(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		fault := ucharness.NewFaultResource(env.Resource)
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, err := uow.NewManager(fault, uow.DefaultOptions{
			DefaultTimeout:      5 * time.Second,
			CleanupTimeout:      2 * time.Second,
			HookTimeout:         2 * time.Second,
			MaxRequiresNewDepth: 4,
			DefaultIsolation:    iso,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		repoA := sequence.NewStore(env.Dialect)
		repoB := sequence.NewStore(env.Dialect)
		tbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-required-shares-single-begin-and-commit", func(t *testing.T) {
			fault.BeginCount.Store(0)
			fault.CommitCount.Store(0)
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				outerScope, _ := mgr.Current(outer)
				if _, err := repoA.Next(outer, "uow01-a", "2026"); err != nil {
					return err
				}
				return mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}, func(inner context.Context) error {
					innerScope, _ := mgr.Current(inner)
					if innerScope.ID() != outerScope.ID() {
						return fmt.Errorf("expected same root scope ID, got %s vs %s", innerScope.ID(), outerScope.ID())
					}
					_, err := repoB.Next(inner, "uow01-b", "2026")
					return err
				})
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if fault.BeginCount.Load() != 1 || fault.CommitCount.Load() != 1 {
				t.Fatalf("Begin=%d Commit=%d, want 1/1", fault.BeginCount.Load(), fault.CommitCount.Load())
			}
			if env.Observer.Count(t, tbl, "tenant_id='t-alpha'") != 2 {
				t.Fatalf("expected 2 committed sequence rows")
			}
		})

		t.Run("negative-inner-succeeds-outer-fails-rolls-back-both", func(t *testing.T) {
			errOuter := errors.New("outer-failed-after-inner")
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				if _, err := repoA.Next(outer, "rb-a", "2026"); err != nil {
					return err
				}
				if err := mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}, func(inner context.Context) error {
					_, err := repoB.Next(inner, "rb-b", "2026")
					return err
				}); err != nil {
					return err
				}
				return errOuter
			})
			if !errors.Is(err, errOuter) {
				t.Fatalf("err = %v, want errors.Is errOuter", err)
			}
			if cnt := env.Observer.Count(t, tbl, "name IN ('rb-a','rb-b')"); cnt != 0 {
				t.Fatalf("expected 0 rows after outer failure, got %d", cnt)
			}
		})

		t.Run("boundary-required-readonly-inside-readwrite-and-vice-versa", func(t *testing.T) {
			// ReadWrite inside ReadOnly Required -> ErrOptionsConflict.
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(outer context.Context) error {
				return mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}, func(inner context.Context) error {
					return nil
				})
			})
			if !errors.Is(err, uow.ErrOptionsConflict) {
				t.Fatalf("RW inside RO err = %v, want ErrOptionsConflict", err)
			}
		})
	})
}

func TestUC_UOW_02_RollbackOnlySwallowedErrorAndExplicit(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr, _, pub, _ := setupEventsResource(t, env, env.Resource)
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
		outTbl := env.Observer.Table("pangolin_events", "outbox")

		t.Run("negative-inner-fails-outer-swallows-returns-ErrRollbackOnly", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				if _, err := seqStore.Next(outer, "swallow-seq", "2026"); err != nil {
					return err
				}
				envMsg, err := distributed.NewEnvelope(outer, "uc-uow", "uc.event", 1, map[string]any{"k": "v"})
				if err != nil {
					return err
				}
				if err := pub.Publish(outer, envMsg); err != nil {
					return err
				}
				// Inner fails, outer swallows error and returns nil!
				_ = mgr.Within(outer, uow.Options{Mode: uow.ReadWrite}, func(inner context.Context) error {
					return errors.New("inner-poison")
				})
				return nil
			})
			if !errors.Is(err, uow.ErrRollbackOnly) {
				t.Fatalf("swallowed inner error = %v, want ErrRollbackOnly", err)
			}
			if cnt := env.Observer.Count(t, seqTbl, "name='swallow-seq'"); cnt != 0 {
				t.Fatalf("expected 0 sequence rows, got %d", cnt)
			}
			if cnt := env.Observer.Count(t, outTbl, ""); cnt != 0 {
				t.Fatalf("expected 0 outbox rows, got %d", cnt)
			}
		})

		t.Run("negative-explicit-SetRollbackOnly-prevents-commit", func(t *testing.T) {
			errCause := errors.New("explicit-poison")
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = seqStore.Next(work, "explicit-rb", "2026")
				sc, ok := uow.Current(work)
				if !ok {
					return errors.New("missing scope")
				}
				if err := sc.SetRollbackOnly(errCause); err != nil {
					return err
				}
				return nil
			})
			if !errors.Is(err, uow.ErrRollbackOnly) || !errors.Is(err, errCause) {
				t.Fatalf("SetRollbackOnly err = %v, want ErrRollbackOnly + errCause", err)
			}
			if cnt := env.Observer.Count(t, seqTbl, "name='explicit-rb'"); cnt != 0 {
				t.Fatalf("expected 0 sequence rows, got %d", cnt)
			}
		})

		t.Run("boundary-happy-commit-persists-both-data-and-outbox", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "good-seq", "2026"); err != nil {
					return err
				}
				envMsg, err := distributed.NewEnvelope(work, "uc-uow", "uc.event", 1, map[string]any{"ok": true})
				if err != nil {
					return err
				}
				return pub.Publish(work, envMsg)
			})
			if err != nil {
				t.Fatalf("happy commit: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='good-seq'") != 1 || env.Observer.Count(t, outTbl, "") != 1 {
				t.Fatalf("expected 1 seq and 1 outbox row")
			}
		})
	})
}

func TestUC_UOW_03_RequiresNewIndependentTransactions(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-child-commits-parent-rolls-back-child-remains", func(t *testing.T) {
			// On SQLite, child writes before parent acquires SQLite's single writer lock.
			var outerID, innerID string
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				s1, _ := mgr.Current(outer)
				outerID = s1.ID()
				if err := mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(inner context.Context) error {
					s2, _ := mgr.Current(inner)
					innerID = s2.ID()
					_, err := seqStore.Next(inner, "rn-child-keep", "2026")
					return err
				}); err != nil {
					return err
				}
				if _, err := seqStore.Next(outer, "rn-parent-abort", "2026"); err != nil {
					return err
				}
				return errors.New("parent-rollback")
			})
			if err == nil {
				t.Fatal("expected parent error")
			}
			if outerID == "" || innerID == "" || outerID == innerID {
				t.Fatalf("expected distinct scope IDs, got outer=%q inner=%q", outerID, innerID)
			}
			if env.Observer.Count(t, seqTbl, "name='rn-child-keep'") != 1 {
				t.Fatal("expected RequiresNew child data to survive parent rollback")
			}
			if env.Observer.Count(t, seqTbl, "name='rn-parent-abort'") != 0 {
				t.Fatal("expected parent data to be rolled back")
			}
		})

		t.Run("negative-parent-catches-child-error-and-commits-parent", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				childErr := mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(inner context.Context) error {
					if _, err := seqStore.Next(inner, "rn-child-fail", "2026"); err != nil {
						return err
					}
					return errors.New("child-failed")
				})
				if childErr == nil {
					return errors.New("expected child error")
				}
				_, err := seqStore.Next(outer, "rn-parent-succeed", "2026")
				return err
			})
			if err != nil {
				t.Fatalf("parent commit after catching RequiresNew error: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='rn-parent-succeed'") != 1 {
				t.Fatal("expected parent data committed")
			}
			if env.Observer.Count(t, seqTbl, "name='rn-child-fail'") != 0 {
				t.Fatal("expected failed RequiresNew child rolled back")
			}
		})

		t.Run("boundary-requiresnew-does-not-see-parent-uncommitted-writes-on-mvcc", func(t *testing.T) {
			if env.Engine == ucharness.SQLite {
				// On SQLite, verify parent read-only + child read-only isolation without write lock conflict.
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(outer context.Context) error {
					return mgr.Within(outer, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(inner context.Context) error {
						_, err := database.Current(inner)
						return err
					})
				})
				if err != nil {
					t.Fatalf("SQLite RO RequiresNew: %v", err)
				}
				return
			}
			var childSawParent int64
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				if _, err := seqStore.Next(outer, "rn-uncommitted", "2026"); err != nil {
					return err
				}
				return mgr.Within(outer, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(inner context.Context) error {
					exec, _ := database.Current(inner)
					p1 := env.Dialect.Placeholder(1)
					return exec.QueryRow(inner, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE name=%s", seqTbl, p1), "rn-uncommitted").Scan(&childSawParent)
				})
			})
			if err != nil {
				t.Fatalf("isolation check: %v", err)
			}
			if childSawParent != 0 {
				t.Fatalf("RequiresNew saw parent uncommitted row (%d)", childSawParent)
			}
		})
	})
}

func TestUC_UOW_04_ParallelRequiresNewUnderSharedParent(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres, ucharness.MySQL}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		repo := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-8-goroutines-parallel-RequiresNew-shared-repo", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(parentWork context.Context) error {
				errs := ucharness.RunBarrier(8, func(idx int) error {
					return mgr.Within(parentWork, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(childWork context.Context) error {
						_, err := repo.Next(childWork, fmt.Sprintf("par-rn-%d", idx), "2026")
						return err
					})
				})
				if len(errs) > 0 {
					return fmt.Errorf("parallel RequiresNew errors: %v", errs)
				}
				_, err := repo.Next(parentWork, "par-rn-parent", "2026")
				return err
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if cnt := env.Observer.Count(t, seqTbl, "tenant_id='t-alpha'"); cnt != 9 {
				t.Fatalf("expected 9 committed sequence rows, got %d", cnt)
			}
		})

		t.Run("negative-failed-parallel-child-rolls-back-without-corrupting-siblings", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(parentWork context.Context) error {
				errs := ucharness.RunBarrier(8, func(idx int) error {
					return mgr.Within(parentWork, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(childWork context.Context) error {
						_, _ = repo.Next(childWork, fmt.Sprintf("par-fail-%d", idx), "2026")
						if idx == 3 {
							return errors.New("child-3-abort")
						}
						return nil
					})
				})
				if len(errs) != 1 {
					return fmt.Errorf("expected 1 child error, got %v", errs)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("parent Within failed: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='par-fail-3'") != 0 {
				t.Fatal("failed child 3 left residue")
			}
			if env.Observer.Count(t, seqTbl, "name LIKE 'par-fail-%'") != 7 {
				t.Fatal("expected 7 sibling RequiresNew rows committed")
			}
		})

		t.Run("boundary-requiresnew-depth-limit-enforced", func(t *testing.T) {
			const depthLimit = 4 // ucharness.Env.NewUOW default MaxRequiresNewDepth
			// Root plus every admitted nested child holds its own connection.
			// With less capacity the pool times out first and masks the limit.
			if env.AppPool != nil && env.AppPool.Config().MaxConns < depthLimit+1 {
				t.Fatalf("fixture capacity too small for depth oracle: %s", poolDiagnostics(env))
			}
			admitted := 0
			acquiredAtRejection := int32(-1)
			var recurse func(context.Context, int) error
			recurse = func(c context.Context, depth int) error {
				if depth > depthLimit+2 {
					return nil
				}
				if depth == depthLimit+1 && env.AppPool != nil {
					acquiredAtRejection = env.AppPool.Stat().AcquiredConns()
				}
				return mgr.Within(c, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(next context.Context) error {
					admitted++
					return recurse(next, depth+1)
				})
			}
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				return recurse(work, 1)
			})
			if !errors.Is(err, uow.ErrDepthExceeded) {
				t.Fatalf("deep RequiresNew err = %v, want ErrDepthExceeded; %s", err, poolDiagnostics(env))
			}
			if admitted != depthLimit {
				t.Fatalf("admitted nested RequiresNew callbacks = %d, want %d", admitted, depthLimit)
			}
			if env.AppPool != nil {
				// Admission rejects the extra level before Begin: only the root and
				// the admitted children hold connections at that point.
				if acquiredAtRejection != depthLimit+1 {
					t.Fatalf("connections held at depth rejection = %d, want %d; %s", acquiredAtRejection, depthLimit+1, poolDiagnostics(env))
				}
				if held := env.AppPool.Stat().AcquiredConns(); held != 0 {
					t.Fatalf("connections still held after rejected depth = %d; %s", held, poolDiagnostics(env))
				}
			}
		})
	})
}

func TestUC_UOW_05_DetachTopLevelReadmission(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_05")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("happy-detach-clears-uow-and-readmits-top-level", func(t *testing.T) {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(outer context.Context) error {
			outerScope, ok := uow.Current(outer)
			if !ok {
				return errors.New("missing outer scope")
			}
			detached := uow.Detach(outer)
			if _, ok := uow.Current(detached); ok {
				return errors.New("detached context must not have active UOW")
			}
			if _, err := database.Current(detached); err == nil {
				return errors.New("detached context must not expose parent executor")
			}
			// Top-level ReadWrite from detached (would conflict if still nested in ReadOnly!).
			return mgr.Within(detached, uow.Options{Mode: uow.ReadWrite}, func(topWork context.Context) error {
				topScope, _ := uow.Current(topWork)
				if topScope.ID() == outerScope.ID() {
					return errors.New("detached operation reused outer scope ID")
				}
				_, err := seqStore.Next(topWork, "detached-seq", "2026")
				return err
			})
		})
		if err != nil {
			t.Fatalf("Detach Within: %v", err)
		}
		if cnt := env.Observer.Count(t, seqTbl, "name='detached-seq'"); cnt != 1 {
			t.Fatalf("expected 1 detached sequence row, got %d", cnt)
		}
	})

	t.Run("negative-revoked-membership-rejected-on-detached-readmission", func(t *testing.T) {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(outer context.Context) error {
			actors.RevokeTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"})
			detached := uow.Detach(outer)
			return mgr.Within(detached, uow.Options{Mode: uow.ReadOnly}, func(topWork context.Context) error {
				return nil
			})
		})
		if err == nil {
			t.Fatal("expected detached re-admission to fail after tenant revocation")
		}
	})

	t.Run("boundary-detach-preserves-tenant-and-scope-binding", func(t *testing.T) {
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 2)
		freshCtx := actors.AsUser(t, "t-alpha", "alice")
		var detached scope.ScopeBinding
		var ok bool
		_ = mgr.Within(freshCtx, uow.Options{Mode: uow.ReadOnly}, func(outer context.Context) error {
			d := uow.Detach(outer)
			detached, ok = scope.Current(d)
			return nil
		})
		if !ok || detached.Ref.TenantID != "t-alpha" || detached.Principal.ID != "alice" {
			t.Fatalf("detached scope binding lost: ok=%v binding=%+v", ok, detached)
		}
	})
}

func TestUC_UOW_06_ReadOnlyRequiredInsideWritableRoot(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-read-allowed-in-readonly-child-then-parent-writes", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				if _, err := seqStore.Next(outer, "ro-sub-seed", "2026"); err != nil {
					return err
				}
				var count int64
				if err := mgr.Within(outer, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(roInner context.Context) error {
					exec, err := database.Current(roInner)
					if err != nil {
						return err
					}
					return exec.QueryRow(roInner, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE name='ro-sub-seed'", seqTbl)).Scan(&count)
				}); err != nil {
					return err
				}
				if count != 1 {
					return fmt.Errorf("expected count=1 inside RO child, got %d", count)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("RO child read: %v", err)
			}
		})

		t.Run("negative-insert-in-readonly-child-rejected-and-poisons-root", func(t *testing.T) {
			p1, p2, p3 := env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3)
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				if _, err := seqStore.Next(outer, "poisoned-outer", "2026"); err != nil {
					return err
				}
				// Even if outer swallows the inner error, root becomes rollback-only!
				_ = mgr.Within(outer, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(roInner context.Context) error {
					exec, _ := database.Current(roInner)
					_, err := exec.Exec(roInner, fmt.Sprintf("INSERT INTO %s (tenant_id, name, period, value) VALUES (%s,%s,%s,1)", seqTbl, p1, p2, p3), "t-alpha", "bad-ro-insert", "2026")
					return err
				})
				return nil
			})
			if !errors.Is(err, uow.ErrRollbackOnly) {
				t.Fatalf("expected ErrRollbackOnly after RO child write attempt, got %v", err)
			}
			if cnt := env.Observer.Count(t, seqTbl, "name IN ('poisoned-outer','bad-ro-insert')"); cnt != 0 {
				t.Fatalf("expected 0 rows after rollback-only, got %d", cnt)
			}
		})

		t.Run("boundary-ro-child-context-expires-when-child-returns", func(t *testing.T) {
			var leakedRO context.Context
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
				if err := mgr.Within(outer, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(roInner context.Context) error {
					leakedRO = roInner
					return nil
				}); err != nil {
					return err
				}
				if _, err := database.Current(leakedRO); err == nil {
					return errors.New("expected leaked RO child context to fail after child returned")
				}
				// Parent outer context still works.
				_, err := seqStore.Next(outer, "outer-still-ok", "2026")
				return err
			})
			if err != nil {
				t.Fatalf("boundary check: %v", err)
			}
		})
	})
}

func TestUC_UOW_07_PropagationRejectsTenantIdentityScopeSwitch(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_07")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	fault := ucharness.NewFaultResource(env.Resource)
	mgr, err := uow.NewManager(fault, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	actors := ucharness.NewActors(t, env, ucharness.WithScopeProviders(customScopeProvider{kind: "org.organization"}))
	alphaAlice := actors.AsUser(t, "t-alpha", "alice")
	actors.GrantTenant(t, "t-beta", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "bob", Kind: "user"}, 1)

	t.Run("negative-required-tenant-switch-returns-ErrTenantMismatch-and-poisons-root", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var nestedErr error
		outerErr := mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			betaOnWork, err := actors.TryAsUser(work, "t-beta", "alice")
			if err != nil {
				return err
			}
			nestedErr = mgr.Within(betaOnWork, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(context.Context) error {
				return nil
			})
			return nil // swallow to prove root is rollback-only
		})
		if !errors.Is(nestedErr, uow.ErrTenantMismatch) || !errors.Is(outerErr, uow.ErrRollbackOnly) {
			t.Fatalf("nestedErr=%v outerErr=%v, want ErrTenantMismatch + ErrRollbackOnly", nestedErr, outerErr)
		}
		if fault.BeginCount.Load() != 1 {
			t.Fatalf("BeginCount=%d, want 1", fault.BeginCount.Load())
		}
	})

	t.Run("negative-requiresnew-tenant-switch-returns-ErrTenantMismatch-zero-second-begin", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var nestedErr error
		_ = mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			betaOnWork, err := actors.TryAsUser(work, "t-beta", "alice")
			if err != nil {
				return err
			}
			nestedErr = mgr.Within(betaOnWork, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(context.Context) error {
				return nil
			})
			return nestedErr
		})
		if !errors.Is(nestedErr, uow.ErrTenantMismatch) || fault.BeginCount.Load() != 1 {
			t.Fatalf("nestedErr=%v BeginCount=%d, want ErrTenantMismatch/1", nestedErr, fault.BeginCount.Load())
		}
	})

	t.Run("negative-required-identity-switch-returns-ErrIdentityMismatch-and-poisons-root", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var nestedErr error
		outerErr := mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			bobOnWork, err := actors.TryAsUser(work, "t-alpha", "bob")
			if err != nil {
				return err
			}
			nestedErr = mgr.Within(bobOnWork, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(context.Context) error {
				return nil
			})
			return nil
		})
		if !errors.Is(nestedErr, uow.ErrIdentityMismatch) || !errors.Is(outerErr, uow.ErrRollbackOnly) {
			t.Fatalf("nestedErr=%v outerErr=%v, want ErrIdentityMismatch + ErrRollbackOnly", nestedErr, outerErr)
		}
		if fault.BeginCount.Load() != 1 {
			t.Fatalf("BeginCount=%d, want 1", fault.BeginCount.Load())
		}
	})

	t.Run("negative-requiresnew-identity-switch-returns-ErrIdentityMismatch-zero-second-begin", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var nestedErr error
		_ = mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			bobOnWork, err := actors.TryAsUser(work, "t-alpha", "bob")
			if err != nil {
				return err
			}
			nestedErr = mgr.Within(bobOnWork, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(context.Context) error {
				return nil
			})
			return nestedErr
		})
		if !errors.Is(nestedErr, uow.ErrIdentityMismatch) || fault.BeginCount.Load() != 1 {
			t.Fatalf("nestedErr=%v BeginCount=%d, want ErrIdentityMismatch/1", nestedErr, fault.BeginCount.Load())
		}
	})

	t.Run("negative-required-scope-switch-returns-ErrScopeMismatch-and-poisons-root", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var nestedErr error
		outerErr := mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			otherScopeCtx, bindErr := actors.Registry.Bind(work, scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"})
			if bindErr != nil {
				return bindErr
			}
			nestedErr = mgr.Within(otherScopeCtx, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(context.Context) error {
				return nil
			})
			return nil
		})
		if !errors.Is(nestedErr, uow.ErrScopeMismatch) || !errors.Is(outerErr, uow.ErrRollbackOnly) {
			t.Fatalf("nestedErr=%v outerErr=%v, want ErrScopeMismatch + ErrRollbackOnly", nestedErr, outerErr)
		}
		if fault.BeginCount.Load() != 1 {
			t.Fatalf("BeginCount=%d, want 1", fault.BeginCount.Load())
		}
	})

	t.Run("negative-requiresnew-scope-switch-returns-ErrScopeMismatch-zero-second-begin", func(t *testing.T) {
		fault.BeginCount.Store(0)
		var nestedErr error
		_ = mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			otherScopeCtx, bindErr := actors.Registry.Bind(work, scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"})
			if bindErr != nil {
				return bindErr
			}
			nestedErr = mgr.Within(otherScopeCtx, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(context.Context) error {
				return nil
			})
			return nestedErr
		})
		if !errors.Is(nestedErr, uow.ErrScopeMismatch) || fault.BeginCount.Load() != 1 {
			t.Fatalf("nestedErr=%v BeginCount=%d, want ErrScopeMismatch/1", nestedErr, fault.BeginCount.Load())
		}
	})

	t.Run("boundary-same-tenant-identity-scope-required-succeeds", func(t *testing.T) {
		fault.BeginCount.Store(0)
		err := mgr.Within(alphaAlice, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			return mgr.Within(work, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(context.Context) error {
				return nil
			})
		})
		if err != nil || fault.BeginCount.Load() != 1 {
			t.Fatalf("same scope nested = (err=%v, begin=%d)", err, fault.BeginCount.Load())
		}
	})
}

type customScopeProvider struct {
	kind string
}

func (p customScopeProvider) Kinds() []string { return []string{p.kind} }
func (p customScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "1"}, nil
}
func (p customScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error {
	return nil
}

func TestUC_UOW_08_NoScopeOrNoWritableTxRefusesPoolAutocommit(t *testing.T) {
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

		t.Run("negative-no-uow-rejects-reads-and-writes", func(t *testing.T) {
			if _, err := database.Current(context.Background()); !errors.Is(err, uow.ErrRequired) {
				t.Fatalf("database.Current(Background) = %v, want ErrRequired", err)
			}
			if _, err := database.Current(ctx); !errors.Is(err, uow.ErrRequired) {
				t.Fatalf("database.Current(no UOW) = %v, want ErrRequired", err)
			}
			if err := mgr.Within(context.Background(), uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrRequired) {
				t.Fatalf("Within without scope = %v, want ErrRequired", err)
			}
		})

		t.Run("negative-nontransactional-readonly-rejects-writes-no-autocommit", func(t *testing.T) {
			// NonTransactional ReadWrite is rejected outright.
			errRW := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.NonTransactional}, func(context.Context) error {
				return nil
			})
			if errRW == nil {
				t.Fatal("expected NonTransactional ReadWrite to be rejected")
			}

			// ReadOnly NonTransactional rejects writes inside callback without autocommit.
			p1, p2, p3 := env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3)
			errWrite := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.NonTransactional}, func(work context.Context) error {
				exec, err := database.Current(work)
				if err != nil {
					return err
				}
				_, err = exec.Exec(work, fmt.Sprintf("INSERT INTO %s (tenant_id, name, period, value) VALUES (%s,%s,%s,1)", seqTbl, p1, p2, p3), "t-alpha", "no-tx-write", "2026")
				return err
			})
			if errWrite == nil {
				t.Fatal("expected write in ReadOnly NonTransactional to fail")
			}
			if cnt := env.Observer.Count(t, seqTbl, "name='no-tx-write'"); cnt != 0 {
				t.Fatalf("expected 0 rows (no autocommit fallback), got %d", cnt)
			}
			_ = seqStore
		})

		t.Run("boundary-readonly-nontransactional-allows-reads-on-non-rls-engine", func(t *testing.T) {
			if env.Engine == ucharness.Postgres {
				// Postgres requires transactions for RLS even on reads; ReadOnly TransactionAuto opens tx.
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
					exec, _ := database.Current(work)
					var cnt int64
					return exec.QueryRow(work, fmt.Sprintf("SELECT COUNT(*) FROM %s", seqTbl)).Scan(&cnt)
				})
				if err != nil {
					t.Fatalf("PG RO read: %v", err)
				}
				return
			}
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.NonTransactional}, func(work context.Context) error {
				exec, _ := database.Current(work)
				var cnt int64
				return exec.QueryRow(work, fmt.Sprintf("SELECT COUNT(*) FROM %s", seqTbl)).Scan(&cnt)
			})
			if err != nil {
				t.Fatalf("NonTransactional RO read: %v", err)
			}
		})
	})
}

func TestUC_UOW_09_ExecutorBusyUnclosedRowsAndRowsErr(t *testing.T) {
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

		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, _ = seqStore.Next(work, "busy-1", "2026")
			_, err := seqStore.Next(work, "busy-2", "2026")
			return err
		})

		t.Run("negative-unclosed-rows-causes-ErrBusy-and-blocks-second-query", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				exec, _ := database.Current(work)
				rows, err := exec.Query(work, fmt.Sprintf("SELECT name FROM %s WHERE tenant_id='t-alpha'", seqTbl))
				if err != nil {
					return err
				}
				// Intentionally do NOT close rows yet: second query on same executor must fail with ErrBusy!
				var dummy string
				err2 := exec.QueryRow(work, fmt.Sprintf("SELECT name FROM %s LIMIT 1", seqTbl)).Scan(&dummy)
				if !errors.Is(err2, uow.ErrBusy) {
					rows.Close()
					return fmt.Errorf("expected ErrBusy while rows open, got %v", err2)
				}
				rows.Close()
				return err2
			})
			if !errors.Is(err, uow.ErrBusy) {
				t.Fatalf("err = %v, want ErrBusy", err)
			}
		})

		t.Run("negative-unclosed-rows-at-callback-exit-prevents-commit", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "leaked-rows-seq", "2026"); err != nil {
					return err
				}
				exec, _ := database.Current(work)
				rows, err := exec.Query(work, fmt.Sprintf("SELECT name FROM %s WHERE tenant_id='t-alpha'", seqTbl))
				if err != nil {
					return err
				}
				_ = rows // Intentionally leaked without Close()!
				return nil
			})
			if !errors.Is(err, uow.ErrBusy) {
				t.Fatalf("unclosed rows at exit err = %v, want ErrBusy", err)
			}
			if cnt := env.Observer.Count(t, seqTbl, "name='leaked-rows-seq'"); cnt != 0 {
				t.Fatalf("expected rollback when rows left unclosed, got %d rows", cnt)
			}
		})

		t.Run("boundary-parallel-queries-on-same-executor-trigger-ErrBusy", func(t *testing.T) {
			var busyCount atomic.Int64
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				exec, _ := database.Current(work)
				rows, qErr := exec.Query(work, fmt.Sprintf("SELECT name FROM %s", seqTbl))
				if qErr != nil {
					return qErr
				}
				defer rows.Close()
				var wg sync.WaitGroup
				start := make(chan struct{})
				for i := 0; i < 3; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						r2, err2 := exec.Query(work, fmt.Sprintf("SELECT name FROM %s", seqTbl))
						if err2 != nil {
							if errors.Is(err2, uow.ErrBusy) {
								busyCount.Add(1)
							}
							return
						}
						r2.Close()
					}()
				}
				close(start)
				wg.Wait()
				return nil
			})
			if err != nil && !errors.Is(err, uow.ErrBusy) {
				t.Fatalf("unexpected error: %v", err)
			}
			if busyCount.Load() != 3 {
				t.Fatalf("expected 3 ErrBusy from overlapping queries on single executor, got %d", busyCount.Load())
			}
		})
	})
}

func TestUC_UOW_10_SaveChangesOnlyFlushesWithoutCommitEventsOrHooks(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_10")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	var handlerRan, completedRan atomic.Int64
	type testEvt struct{ Name string }
	mgr, bus, pub, _ := setupEventsResource(t, env, env.Resource, local.Handler{
		Event: testEvt{},
		Handle: func(context.Context, any) error {
			handlerRan.Add(1)
			return nil
		},
	})
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
	outTbl := env.Observer.Table("pangolin_events", "outbox")

	t.Run("happy-savechanges-flushes-but-events-hooks-wait-and-outer-error-rolls-back", func(t *testing.T) {
		errAfterSave := errors.New("fail-after-savechanges")
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				completedRan.Add(1)
				return nil
			})
			if _, err := seqStore.Next(work, "savechanges-seq", "2026"); err != nil {
				return err
			}
			if err := bus.Enqueue(work, testEvt{Name: "ev1"}); err != nil {
				return err
			}
			envMsg, _ := distributed.NewEnvelope(work, "uc-uow", "uc.event", 1, map[string]any{"x": 1})
			if err := pub.Publish(work, envMsg); err != nil {
				return err
			}
			if err := sc.SaveChanges(work); err != nil {
				return err
			}
			// After SaveChanges, Local Event and OnCompleted MUST NOT have executed yet!
			if handlerRan.Load() != 0 {
				return errors.New("SaveChanges prematurely drained local events")
			}
			if completedRan.Load() != 0 {
				return errors.New("SaveChanges prematurely ran OnCompleted")
			}
			// Independent Observer cannot see uncommitted flushed data either.
			if cnt := env.Observer.Count(t, seqTbl, "name='savechanges-seq'"); cnt != 0 {
				return fmt.Errorf("Observer saw uncommitted data after SaveChanges: %d", cnt)
			}
			return errAfterSave
		})
		if !errors.Is(err, errAfterSave) {
			t.Fatalf("err = %v, want errAfterSave", err)
		}
		if handlerRan.Load() != 0 || completedRan.Load() != 0 {
			t.Fatalf("handler=%d completed=%d, want 0/0", handlerRan.Load(), completedRan.Load())
		}
		if env.Observer.Count(t, seqTbl, "name='savechanges-seq'") != 0 || env.Observer.Count(t, outTbl, "") != 0 {
			t.Fatal("expected full rollback after SaveChanges + outer error")
		}
	})

	t.Run("negative-savechanges-after-rollback-only-rejected", func(t *testing.T) {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			_ = sc.SetRollbackOnly(errors.New("poisoned"))
			return sc.SaveChanges(work)
		})
		if !errors.Is(err, uow.ErrRollbackOnly) {
			t.Fatalf("SaveChanges on rollback-only err = %v, want ErrRollbackOnly", err)
		}
	})

	t.Run("boundary-savechanges-then-nil-commits-and-drains-once", func(t *testing.T) {
		handlerRan.Store(0)
		completedRan.Store(0)
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			sc, _ := uow.Current(work)
			_ = sc.OnCompleted(func(context.Context, uow.Completion) error {
				completedRan.Add(1)
				return nil
			})
			if _, err := seqStore.Next(work, "sc-commit", "2026"); err != nil {
				return err
			}
			if err := bus.Enqueue(work, testEvt{Name: "ev2"}); err != nil {
				return err
			}
			return sc.SaveChanges(work)
		})
		if err != nil {
			t.Fatalf("SaveChanges + commit: %v", err)
		}
		if handlerRan.Load() != 1 || completedRan.Load() != 1 {
			t.Fatalf("handler=%d completed=%d, want 1/1", handlerRan.Load(), completedRan.Load())
		}
		if env.Observer.Count(t, seqTbl, "name='sc-commit'") != 1 {
			t.Fatal("expected committed row after SaveChanges + nil")
		}
	})
}

func TestUC_UOW_14_EarliestDeadlineWinsInnerCannotExtendParent(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-earliest-parent-deadline-wins-and-inner-cannot-extend", func(t *testing.T) {
			var outerDL, innerDL time.Time
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly, Timeout: 200 * time.Millisecond}, func(work context.Context) error {
				var ok bool
				outerDL, ok = work.Deadline()
				if !ok {
					return errors.New("missing outer deadline")
				}
				// Inner Required asks for 10s -> MUST NOT extend outer 200ms deadline!
				return mgr.Within(work, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required, Timeout: 10 * time.Second}, func(inner context.Context) error {
					innerDL, ok = inner.Deadline()
					if !ok {
						return errors.New("missing inner deadline")
					}
					return nil
				})
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if innerDL.After(outerDL) {
				t.Fatalf("inner Required extended deadline: inner=%v > outer=%v", innerDL, outerDL)
			}
		})

		t.Run("negative-inner-shorter-timeout-tightens-inner-deadline", func(t *testing.T) {
			var outerDL, innerDL time.Time
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly, Timeout: 5 * time.Second}, func(work context.Context) error {
				outerDL, _ = work.Deadline()
				return mgr.Within(work, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required, Timeout: 50 * time.Millisecond}, func(inner context.Context) error {
					innerDL, _ = inner.Deadline()
					return nil
				})
			})
			if !innerDL.Before(outerDL) {
				t.Fatalf("shorter inner timeout did not tighten deadline: inner=%v outer=%v", innerDL, outerDL)
			}
		})

		t.Run("boundary-requires-new-respects-parent-ctx-deadline-unless-detached", func(t *testing.T) {
			ctxShort, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
			defer cancel()
			parentDL, _ := ctxShort.Deadline()
			var rnDL time.Time
			_ = mgr.Within(ctxShort, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				return mgr.Within(work, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew, Timeout: 5 * time.Second}, func(rn context.Context) error {
					rnDL, _ = rn.Deadline()
					return nil
				})
			})
			if rnDL.After(parentDL) {
				t.Fatalf("RequiresNew extended parent ctx deadline: %v > %v", rnDL, parentDL)
			}
		})
	})
}

func TestUC_UOW_19_ResourceKeyMismatchRejectedAndRolledBack(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_19")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))

	res2, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1, Key: "uow-19-secondary"})
	if err != nil {
		t.Fatalf("sqlite.Open secondary: %v", err)
	}
	t.Cleanup(func() { _ = res2.Pool().Close() })

	var currentKey atomic.Value
	currentKey.Store("primary")
	resolver := func(context.Context) (uow.Resource, error) {
		if currentKey.Load().(string) == "secondary" {
			return res2, nil
		}
		return env.Resource, nil
	}
	mgr, err := uow.NewRoutingManager(routingResolverFunc(resolver), uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewRoutingManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("negative-different-resource-key-in-same-root-returns-ErrResourceMismatch-and-rolls-back", func(t *testing.T) {
		currentKey.Store("primary")
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if _, err := seqStore.Next(work, "uow19-rb", "2026"); err != nil {
				return err
			}
			// Calling CheckResource for a second DB identity in the same root -> UOW_RESOURCE_MISMATCH!
			return uow.CheckResource(work, res2.DatabaseKey(), true)
		})
		if !errors.Is(err, uow.ErrResourceMismatch) {
			t.Fatalf("err = %v, want ErrResourceMismatch", err)
		}
		if env.Observer.Count(t, seqTbl, "name='uow19-rb'") != 0 {
			t.Fatal("ErrResourceMismatch left committed DB row")
		}
	})

	t.Run("happy-same-resource-key-in-nested-required-succeeds", func(t *testing.T) {
		currentKey.Store("primary")
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return mgr.Within(work, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}, func(inner context.Context) error {
				_, err := seqStore.Next(inner, "uow19-ok", "2026")
				return err
			})
		})
		if err != nil || env.Observer.Count(t, seqTbl, "name='uow19-ok'") != 1 {
			t.Fatalf("same resource nested Required err=%v", err)
		}
	})

	t.Run("boundary-requires-new-may-use-different-resource-key", func(t *testing.T) {
		currentKey.Store("primary")
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			currentKey.Store("secondary")
			return mgr.Within(work, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(context.Context) error {
				return nil
			})
		})
		if err != nil {
			t.Fatalf("RequiresNew with different resource key failed: %v", err)
		}
	})
}

type routingResolverFunc func(context.Context) (uow.Resource, error)

func (f routingResolverFunc) Resolve(ctx context.Context) (uow.Resource, error) { return f(ctx) }

func TestUC_UOW_20_SingleConnPoolRequiresNewTimeoutAndDepthLimit(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("negative-max-requires-new-depth-exceeded", func(t *testing.T) {
			mgr, _ := uow.NewManager(env.Resource, uow.DefaultOptions{
				DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second,
				MaxRequiresNewDepth: 1, DefaultIsolation: uow.ReadCommitted,
			})
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(w1 context.Context) error {
				return mgr.Within(w1, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(w2 context.Context) error {
					return mgr.Within(w2, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(context.Context) error {
						return nil
					})
				})
			})
			if !errors.Is(err, uow.ErrDepthExceeded) {
				t.Fatalf("depth exceeded err = %v, want ErrDepthExceeded", err)
			}
		})

		t.Run("negative-single-conn-pool-requires-new-fails-within-deadline", func(t *testing.T) {
			copyEnv := *env
			if env.Engine == ucharness.Postgres {
				cfg := env.AppPool.Config()
				cfg.MaxConns = 1
				cfg.MinConns = 0
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer pool.Close()
				copyEnv.Resource = &postgres.Resource{Pool: pool, Key: "single-connection"}
			} else {
				env.DB.SetMaxOpenConns(1)
				defer env.DB.SetMaxOpenConns(8)
			}
			mgr := copyEnv.NewUOW()
			start := time.Now()
			childRan := false
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Timeout: 150 * time.Millisecond}, func(work context.Context) error {
				return mgr.Within(work, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew, Timeout: 100 * time.Millisecond}, func(context.Context) error {
					childRan = true
					return nil
				})
			})
			if err == nil || time.Since(start) > 2*time.Second {
				t.Fatalf("expected bounded timeout error, got err=%v elapsed=%v", err, time.Since(start))
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("pool wait failure lost its deadline cause: %v", err)
			}
			if childRan {
				t.Fatal("RequiresNew callback ran without its own connection")
			}
			if pg, ok := copyEnv.Resource.(*postgres.Resource); ok {
				if held := pg.Pool.Stat().AcquiredConns(); held != 0 {
					t.Fatalf("single-connection pool still holds %d connection(s)", held)
				}
			}
		})

		t.Run("happy-requires-new-succeeds-within-depth-and-pool-capacity", func(t *testing.T) {
			mgr := env.NewUOW()
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				return mgr.Within(work, uow.Options{Mode: uow.ReadOnly, Propagation: uow.RequiresNew}, func(context.Context) error { return nil })
			}); err != nil {
				t.Fatalf("RequiresNew failed: %v", err)
			}
		})
	})
}

func TestUC_UOW_22_ReuseClosedScopeContextReturnsUOWClosed(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "uow_22")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	var leakedCtx context.Context
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		leakedCtx = work
		return nil
	}); err != nil {
		t.Fatalf("Within: %v", err)
	}

	t.Run("negative-current-false-and-executor-returns-ErrClosed-after-scope-ends", func(t *testing.T) {
		if _, ok := uow.Current(leakedCtx); ok {
			t.Fatal("expected uow.Current(leakedCtx) == false after scope closed")
		}
		ex, err := database.Current(leakedCtx)
		if err == nil && ex != nil {
			_, qErr := ex.Exec(leakedCtx, "SELECT 1")
			if !errors.Is(qErr, uow.ErrClosed) {
				t.Fatalf("stale executor Exec err = %v, want ErrClosed", qErr)
			}
		} else if !errors.Is(err, uow.ErrClosed) && !errors.Is(err, uow.ErrRequired) {
			t.Fatalf("database.Current(leakedCtx) err = %v", err)
		}
	})

	t.Run("negative-leaked-readonly-child-ctx-also-closed-after-child-returns", func(t *testing.T) {
		var leakedChild context.Context
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(parent context.Context) error {
			_ = mgr.Within(parent, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required}, func(child context.Context) error {
				leakedChild = child
				return nil
			})
			if err := uow.Check(leakedChild, false); !errors.Is(err, uow.ErrClosed) {
				return fmt.Errorf("leaked child Check err = %v, want ErrClosed", err)
			}
			return nil
		})
	})

	t.Run("happy-active-scope-context-passes-uow-check", func(t *testing.T) {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return uow.Check(work, true)
		}); err != nil {
			t.Fatalf("active Check failed: %v", err)
		}
	})
}

func TestUC_UOW_23_NewRoutingManagerRoutesByTenant(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))

		resAlpha := ucharness.NewFaultResource(env.Resource)
		resBeta := ucharness.NewFaultResource(env.Resource)

		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, err := uow.NewRoutingManager(routingResolverFunc(func(ctx context.Context) (uow.Resource, error) {
			b, ok := scope.Current(ctx)
			if !ok {
				return nil, scope.ErrDenied
			}
			if b.Ref.TenantID == "t-beta" {
				return resBeta, nil
			}
			return resAlpha, nil
		}), uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
			MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})
		if err != nil {
			t.Fatalf("NewRoutingManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		t.Run("happy-routes-alpha-and-beta-to-distinct-resources", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil }); err != nil {
				t.Fatalf("alpha Within: %v", err)
			}
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil }); err != nil {
				t.Fatalf("beta Within: %v", err)
			}
			if resAlpha.BeginCount.Load() != 1 || resBeta.BeginCount.Load() != 1 {
				t.Fatalf("BeginCounts alpha=%d beta=%d, want 1/1", resAlpha.BeginCount.Load(), resBeta.BeginCount.Load())
			}
		})

		t.Run("negative-unbound-context-rejected-by-resolver", func(t *testing.T) {
			if err := mgr.Within(context.Background(), uow.Options{Mode: uow.ReadOnly}, func(context.Context) error { return nil }); err == nil {
				t.Fatal("expected unbound Within to fail")
			}
		})

		t.Run("boundary-nil-resolver-rejected-at-construction", func(t *testing.T) {
			if _, err := uow.NewRoutingManager(nil, uow.DefaultOptions{
				DefaultTimeout: time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, DefaultIsolation: uow.Serializable,
			}); err == nil {
				t.Fatal("expected nil resolver to fail")
			}
		})
	})
}

// poolDiagnostics reports connection capacity and usage without credentials.
func poolDiagnostics(env *ucharness.Env) string {
	if env.AppPool != nil {
		s := env.AppPool.Stat()
		return fmt.Sprintf("postgres app pool max=%d acquired=%d total=%d emptyAcquire=%d", env.AppPool.Config().MaxConns, s.AcquiredConns(), s.TotalConns(), s.EmptyAcquireCount())
	}
	if env.DB != nil {
		s := env.DB.Stats()
		return fmt.Sprintf("%s pool maxOpen=%d inUse=%d open=%d waitCount=%d", env.Engine, s.MaxOpenConnections, s.InUse, s.OpenConnections, s.WaitCount)
	}
	return string(env.Engine) + " pool diagnostics unavailable"
}
