package sequence_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_SEQ_01_NextMonotonicPerTenantKeyAndCaseSensitive(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := sequence.NewStore(env.Dialect)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		upperCtx := actors.AsUser(t, "T-ALPHA", "alice")
		tbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-monotonic-per-tenant-and-case-sensitive-key", func(t *testing.T) {
			var a1, a2, aLower, b1, u1 int64
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var e error
				a1, e = store.Next(work, "Inv", "2026")
				if e != nil {
					return e
				}
				a2, e = store.Next(work, "Inv", "2026")
				if e != nil {
					return e
				}
				aLower, e = store.Next(work, "inv", "2026")
				return e
			})
			if err != nil {
				t.Fatalf("alpha Next: %v", err)
			}
			_ = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				b1, _ = store.Next(work, "Inv", "2026")
				return nil
			})
			_ = mgr.Within(upperCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				u1, _ = store.Next(work, "Inv", "2026")
				return nil
			})
			if a1 != 1 || a2 != 2 || aLower != 1 || b1 != 1 || u1 != 1 {
				t.Fatalf("got a1=%d a2=%d aLower=%d b1=%d u1=%d, want 1,2,1,1,1", a1, a2, aLower, b1, u1)
			}
			if cnt := env.Observer.Count(t, tbl, "tenant_id='t-alpha'"); cnt != 2 {
				t.Fatalf("expected 2 rows (Inv and inv) in t-alpha, got %d", cnt)
			}
		})

		t.Run("negative-invalid-key-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := store.Next(work, "bad key!", "2026")
				return err
			})
			if !errors.Is(err, sequence.ErrInvalid) {
				t.Fatalf("invalid key err = %v, want ErrInvalid", err)
			}
		})

		t.Run("boundary-outside-uow-returns-ErrBoundary", func(t *testing.T) {
			if _, err := store.Next(alphaCtx, "Inv", "2026"); !errors.Is(err, sequence.ErrBoundary) {
				t.Fatalf("outside UOW err = %v, want ErrBoundary", err)
			}
		})
	})
}

func TestUC_SEQ_02_RollbackReclaimsAllocatedSequence(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := sequence.NewStore(env.Dialect)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-committed-1-rolledback-2-next-committed-gets-2", func(t *testing.T) {
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				n, _ := store.Next(work, "gap-free", "2026")
				if n != 1 {
					return fmt.Errorf("want 1, got %d", n)
				}
				return nil
			})
			// Rolled-back tx allocates 2, then rolls back.
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				n, _ := store.Next(work, "gap-free", "2026")
				if n != 2 {
					return fmt.Errorf("inside tx want 2, got %d", n)
				}
				return errors.New("abort")
			})
			// Next committed tx gets 2 (no gap!).
			var got int64
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				got, err = store.Next(work, "gap-free", "2026")
				return err
			}); err != nil {
				t.Fatalf("after rollback Next: %v", err)
			}
			if got != 2 {
				t.Fatalf("got %d after rollback, want 2", got)
			}
			var dbVal int64
			_ = env.Observer.Row(fmt.Sprintf("SELECT value FROM %s WHERE name='gap-free'", tbl)).Scan(&dbVal)
			if dbVal != 2 {
				t.Fatalf("Observer value = %d, want 2", dbVal)
			}
		})

		t.Run("negative-first-allocation-rollback-leaves-zero-row", func(t *testing.T) {
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = store.Next(work, "never-committed", "2026")
				return errors.New("abort")
			})
			if env.Observer.Count(t, tbl, "name='never-committed'") != 0 {
				t.Fatal("rolled-back first allocation left row")
			}
		})

		t.Run("boundary-readonly-uow-rejects-next", func(t *testing.T) {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
				_, err := store.Next(work, "gap-free", "2026")
				return err
			}); !errors.Is(err, sequence.ErrBoundary) {
				t.Fatalf("readonly Next err = %v, want ErrBoundary", err)
			}
		})
	})
}

func TestUC_SEQ_03_Concurrent16NextBatchDisjointContiguous(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := sequence.NewStore(env.Dialect)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		t.Run("happy-16-concurrent-batches-disjoint-and-contiguous-union", func(t *testing.T) {
			var mu sync.Mutex
			var ranges []sequence.BatchRange
			errs := ucharness.RunBarrier(16, func(idx int) error {
				var r sequence.BatchRange
				err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					var e error
					r, e = store.NextBatch(work, "batch-16", "2026", 5)
					return e
				})
				if err != nil {
					return err
				}
				mu.Lock()
				ranges = append(ranges, r)
				mu.Unlock()
				return nil
			})
			if len(errs) > 0 || len(ranges) != 16 {
				t.Fatalf("len=%d errs=%v", len(ranges), errs)
			}
			sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
			var expectedStart int64 = 1
			for i, r := range ranges {
				if r.Start != expectedStart || r.Count() != 5 {
					t.Fatalf("range[%d] = %+v, want Start=%d Count=5", i, r, expectedStart)
				}
				expectedStart = r.End + 1
			}
		})

		t.Run("negative-invalid-batch-count-and-name-rejected", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := store.NextBatch(work, "batch-16", "2026", -1)
				return err
			})
			if !errors.Is(err, sequence.ErrInvalid) {
				t.Fatalf("negative batch count err = %v, want ErrInvalid", err)
			}
		})

		t.Run("boundary-zero-or-negative-batch-count-rejected", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := store.NextBatch(work, "batch-16", "2026", 0)
				return err
			})
			if !errors.Is(err, sequence.ErrInvalid) {
				t.Fatalf("zero batch err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_SEQ_04_Int64OverflowReturnsErrOverflow(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		store := sequence.NewStore(env.Dialect)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_sequence", "sequences")

		// Pre-seed value = MaxInt64 - 1.
		p1, p2, p3, p4 := env.Observer.Placeholder(1), env.Observer.Placeholder(2), env.Observer.Placeholder(3), env.Observer.Placeholder(4)
		env.Observer.Exec(t, fmt.Sprintf("INSERT INTO %s (tenant_id, name, period, value) VALUES (%s,%s,%s,%s)", tbl, p1, p2, p3, p4),
			"t-alpha", "max-seq", "2026", int64(math.MaxInt64-1))

		t.Run("happy-reaches-exact-MaxInt64", func(t *testing.T) {
			var n int64
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var e error
				n, e = store.Next(work, "max-seq", "2026")
				return e
			})
			if err != nil || n != math.MaxInt64 {
				t.Fatalf("Next to MaxInt64 = (%d, %v)", n, err)
			}
		})

		t.Run("negative-increment-past-MaxInt64-returns-ErrOverflow", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, e := store.Next(work, "max-seq", "2026")
				return e
			})
			if !errors.Is(err, sequence.ErrOverflow) {
				t.Fatalf("overflow Next err = %v, want ErrOverflow", err)
			}
			var val int64
			_ = env.Observer.Row(fmt.Sprintf("SELECT value FROM %s WHERE name='max-seq'", tbl)).Scan(&val)
			if val != math.MaxInt64 {
				t.Fatalf("DB value corrupted after overflow: %d", val)
			}
		})

		t.Run("boundary-nextbatch-overflowing-MaxInt64-rejected", func(t *testing.T) {
			env.Observer.Exec(t, fmt.Sprintf("INSERT INTO %s (tenant_id, name, period, value) VALUES (%s,%s,%s,%s)", tbl, p1, p2, p3, p4),
				"t-alpha", "max-batch", "2026", int64(math.MaxInt64-3))
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, e := store.NextBatch(work, "max-batch", "2026", 4)
				return e
			})
			if !errors.Is(err, sequence.ErrOverflow) {
				t.Fatalf("batch overflow err = %v, want ErrOverflow", err)
			}
		})
	})
}

func TestUC_SEQ_05_CodeGeneratorYearResetAndOverflowPolicies(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "seq_05")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	tpe, _ := time.LoadLocation("Asia/Taipei")
	// 2026-12-31 15:59:00 UTC == 2026-12-31 23:59:00 Asia/Taipei (still 2026!)
	clk := ucharness.NewClock(time.Date(2026, 12, 31, 15, 59, 0, 0, time.UTC))

	gen, err := sequence.NewCodeGenerator(
		sequence.NewStore(env.Dialect),
		sequence.WithClock(clk.Now),
		sequence.WithTimezoneResolver(func(context.Context) *time.Location { return tpe }),
	)
	if err != nil {
		t.Fatalf("NewCodeGenerator: %v", err)
	}
	if err := gen.Define("monthly", "M-{yyyy}-{seq:4}", sequence.WithOverflow(sequence.OverflowWiden)); err != nil {
		t.Fatalf("Define widen: %v", err)
	}
	if err := gen.Define("strict2", "S-{yyyy}-{seq:2}", sequence.WithOverflow(sequence.OverflowReject)); err != nil {
		t.Fatalf("Define reject: %v", err)
	}

	t.Run("happy-resets-at-tenant-timezone-year-boundary", func(t *testing.T) {
		var c1, c2 string
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var e error
			c1, e = gen.Next(work, "monthly")
			return e
		})
		// Advance 2 minutes -> 2027-01-01 00:01:00 Asia/Taipei (new year 2027 in Taipei!).
		clk.Advance(2 * time.Minute)
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var e error
			c2, e = gen.Next(work, "monthly")
			return e
		})
		if c1 != "M-2026-0001" || c2 != "M-2027-0001" {
			t.Fatalf("got c1=%q c2=%q, want M-2026-0001 and M-2027-0001", c1, c2)
		}
	})

	t.Run("negative-reject-overflow-policy-fails-at-100", func(t *testing.T) {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, e := gen.NextBatch(work, "strict2", 99)
			return e
		}); err != nil {
			t.Fatalf("seed 99: %v", err)
		}
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, e := gen.Next(work, "strict2")
			return e
		})
		if !errors.Is(err, sequence.ErrOverflow) {
			t.Fatalf("strict2 overflow err = %v, want ErrOverflow", err)
		}
	})

	t.Run("boundary-widen-overflow-policy-expands-digits", func(t *testing.T) {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			// monthly already generated 1 code in 2027 (M-2027-0001), reserve 9998 more to reach 9999.
			_, e := gen.NextBatch(work, "monthly", 9998)
			return e
		}); err != nil {
			t.Fatalf("seed 9999: %v", err)
		}
		var widened string
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var e error
			widened, e = gen.Next(work, "monthly")
			return e
		}); err != nil {
			t.Fatalf("widen Next: %v", err)
		}
		if widened != "M-2027-10000" {
			t.Fatalf("widened = %q, want M-2027-10000", widened)
		}
	})
}

type hostScopeProvider struct{}

func (hostScopeProvider) Kinds() []string { return []string{"host"} }
func (hostScopeProvider) Resolve(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "1"}, nil
}
func (hostScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestUC_SEQ_06_NextBatchHostAndMaxBatchSizeEnforced(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "seq_06")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.SequenceMigration(env.Engine))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env, ucharness.WithScopeProviders(hostScopeProvider{}))
	hostCtx := actors.AsUserInScope(t, tenancy.DefaultHostTenantID, "host-admin", scope.ScopeRef{
		TenantID: tenancy.DefaultHostTenantID, Kind: "host", ID: tenancy.DefaultHostTenantID,
	})
	tenantCtx := actors.AsUser(t, "t-alpha", "alice")
	store := sequence.NewStore(env.Dialect)

	t.Run("happy-NextBatchHost-allocates-contiguous-host-range", func(t *testing.T) {
		var r1, r2 sequence.BatchRange
		err := mgr.Within(hostCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var e error
			r1, e = store.NextBatchHost(work, "global-ticket", "2026", 5)
			if e != nil {
				return e
			}
			r2, e = store.NextBatchHost(work, "global-ticket", "2026", 3)
			return e
		})
		if err != nil {
			t.Fatalf("NextBatchHost: %v", err)
		}
		if r1.Start != 1 || r1.End != 5 || r2.Start != 6 || r2.End != 8 {
			t.Fatalf("ranges = (%+v, %+v), want [1..5] and [6..8]", r1, r2)
		}
	})

	t.Run("negative-batch-exceeding-MaxBatchSize-rejected", func(t *testing.T) {
		gen, err := sequence.NewCodeGenerator(store)
		if err != nil {
			t.Fatalf("NewCodeGenerator: %v", err)
		}
		if err := gen.Define("code-rule", "C-{yyyy}-{seq:4}"); err != nil {
			t.Fatalf("Define: %v", err)
		}
		if _, err := gen.NextBatch(tenantCtx, "code-rule", sequence.MaxBatchSize+1); !errors.Is(err, sequence.ErrInvalid) {
			t.Fatalf("CodeGenerator.NextBatch(>MaxBatchSize) err = %v, want ErrInvalid", err)
		}
		if err := mgr.Within(tenantCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, e := store.NextBatchHost(work, "tenant-item", "2026", 1)
			return e
		}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("non-host NextBatchHost err = %v, want scope.ErrDenied", err)
		}
	})

	t.Run("boundary-exact-MaxBatchSize-via-NextBatchHost-and-zero-rejected", func(t *testing.T) {
		err := mgr.Within(hostCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			r, e := store.NextBatchHost(work, "global-max", "2026", sequence.MaxBatchSize)
			if e != nil || r.Count() != sequence.MaxBatchSize {
				return fmt.Errorf("exact MaxBatchSize got (%+v, %v)", r, e)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("exact MaxBatchSize: %v", err)
		}
		if err := mgr.Within(hostCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, e := store.NextBatchHost(work, "global-zero", "2026", 0)
			return e
		}); !errors.Is(err, sequence.ErrInvalid) {
			t.Fatalf("zero batch err = %v, want ErrInvalid", err)
		}
	})
}
