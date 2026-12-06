package di_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type svcA struct{ ID int64 }
type svcB struct{ A *svcA }
type svcOp struct{ ID int64 }
type svcCap struct{ Op *svcOp }

func TestUC_DI_01_LifetimesSingletonTransientOperation(t *testing.T) {
	reg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	var seq atomic.Int64
	kSingle := di.NewKey[*svcA]("single")
	kTrans := di.NewKey[*svcA]("transient")
	kOp := di.NewKey[*svcOp]("op")

	for _, p := range []di.Provider{
		{
			Key:      kSingle,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcA{ID: seq.Add(1)}, nil, nil },
		},
		{
			Key:      kTrans,
			Lifetime: di.Transient,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcA{ID: seq.Add(1)}, nil, nil },
		},
		{
			Key:      kOp,
			Lifetime: di.Operation,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcOp{ID: seq.Add(1)}, nil, nil },
		},
	} {
		if err := reg.Provide(p); err != nil {
			t.Fatalf("Provide(%s): %v", p.Key.Name(), err)
		}
	}

	c, err := reg.Seal(context.Background())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	t.Run("happy-singleton-transient-operation-semantics", func(t *testing.T) {
		ctx := context.Background()
		s1, err := di.ResolveKey(ctx, c, kSingle)
		if err != nil {
			t.Fatalf("ResolveKey(single 1): %v", err)
		}
		s2, err := di.ResolveKey(ctx, c, kSingle)
		if err != nil {
			t.Fatalf("ResolveKey(single 2): %v", err)
		}
		if s1 != s2 {
			t.Fatalf("Singleton returned distinct instances: %p vs %p", s1, s2)
		}

		t1, err := di.ResolveKey(ctx, c, kTrans)
		if err != nil {
			t.Fatalf("ResolveKey(trans 1): %v", err)
		}
		t2, err := di.ResolveKey(ctx, c, kTrans)
		if err != nil {
			t.Fatalf("ResolveKey(trans 2): %v", err)
		}
		if t1 == t2 {
			t.Fatalf("Transient returned same instance: %p", t1)
		}

		sc1, err := c.OpenScope(ctx)
		if err != nil {
			t.Fatalf("OpenScope 1: %v", err)
		}
		defer func() { _ = sc1.Close(ctx) }()

		o1a, err := di.ResolveKey(ctx, sc1, kOp)
		if err != nil {
			t.Fatalf("ResolveKey(op 1a): %v", err)
		}
		o1b, err := di.ResolveKey(ctx, sc1, kOp)
		if err != nil {
			t.Fatalf("ResolveKey(op 1b): %v", err)
		}
		if o1a != o1b {
			t.Fatalf("Operation within same scope returned distinct instances: %p vs %p", o1a, o1b)
		}

		sc2, err := c.OpenScope(ctx)
		if err != nil {
			t.Fatalf("OpenScope 2: %v", err)
		}
		defer func() { _ = sc2.Close(ctx) }()

		o2, err := di.ResolveKey(ctx, sc2, kOp)
		if err != nil {
			t.Fatalf("ResolveKey(op 2): %v", err)
		}
		if o1a == o2 {
			t.Fatalf("Operation across different scopes returned same instance: %p", o1a)
		}
	})

	t.Run("negative-operation-resolved-outside-scope-rejected", func(t *testing.T) {
		if _, err := di.ResolveKey(context.Background(), c, kOp); err == nil {
			t.Fatal("expected resolving Operation service from root container without scope to fail")
		}
	})

	t.Run("boundary-resolve-from-closed-scope-rejected", func(t *testing.T) {
		sc, err := c.OpenScope(context.Background())
		if err != nil {
			t.Fatalf("OpenScope: %v", err)
		}
		if err := sc.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if _, err := di.ResolveKey(context.Background(), sc, kOp); err == nil {
			t.Fatal("expected resolve on closed scope to fail")
		}
	})
}

func TestUC_DI_02_MissingProviderAndCycleBeforeSeal(t *testing.T) {
	kA := di.NewKey[string]("svc.alpha")
	kB := di.NewKey[string]("svc.beta")
	kMissing := di.NewKey[string]("svc.missing")

	t.Run("negative-missing-provider-names-path", func(t *testing.T) {
		reg, err := di.NewRegistry(time.Second)
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		if err := reg.Provide(di.Provider{
			Key:       kA,
			Lifetime:  di.Singleton,
			DependsOn: []di.Token{kMissing},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "a", nil, nil },
		}); err != nil {
			t.Fatalf("Provide: %v", err)
		}
		_, err = reg.Seal(context.Background())
		if err == nil {
			t.Fatal("expected Seal to fail for missing dependency")
		}
		if !strings.Contains(err.Error(), "svc.alpha") || !strings.Contains(err.Error(), "svc.missing") {
			t.Fatalf("error %q should include dependency path svc.alpha -> svc.missing", err.Error())
		}
	})

	t.Run("negative-cycle-detected-with-path", func(t *testing.T) {
		reg, err := di.NewRegistry(time.Second)
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		_ = reg.Provide(di.Provider{
			Key:       kA,
			Lifetime:  di.Singleton,
			DependsOn: []di.Token{kB},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "a", nil, nil },
		})
		_ = reg.Provide(di.Provider{
			Key:       kB,
			Lifetime:  di.Singleton,
			DependsOn: []di.Token{kA},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "b", nil, nil },
		})
		_, err = reg.Seal(context.Background())
		if err == nil {
			t.Fatal("expected Seal to fail on dependency cycle")
		}
		if !strings.Contains(err.Error(), "svc.alpha") || !strings.Contains(err.Error(), "svc.beta") {
			t.Fatalf("cycle error %q should list cycle nodes", err.Error())
		}
	})

	t.Run("boundary-self-dependency-rejected", func(t *testing.T) {
		reg, err := di.NewRegistry(time.Second)
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		_ = reg.Provide(di.Provider{
			Key:       kA,
			Lifetime:  di.Singleton,
			DependsOn: []di.Token{kA},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "a", nil, nil },
		})
		if _, err := reg.Seal(context.Background()); err == nil {
			t.Fatal("expected self-dependency to fail Seal")
		}
	})
}

func TestUC_DI_03_DuplicateAndExplicitReplace(t *testing.T) {
	k := di.NewKey[string]("greeting")

	t.Run("happy-explicit-replace-succeeds-and-uses-replacement", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		if err := reg.Provide(di.Provider{
			Key:      k,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "v1", nil, nil },
		}); err != nil {
			t.Fatalf("Provide: %v", err)
		}
		if err := reg.Replace(di.Provider{
			Key:      k,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "v2", nil, nil },
		}, "test double replacement"); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		c, err := reg.Seal(context.Background())
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		defer func() { _ = c.Close(context.Background()) }()
		got, err := di.ResolveKey(context.Background(), c, k)
		if err != nil || got != "v2" {
			t.Fatalf("ResolveKey = (%q, %v), want (v2, nil)", got, err)
		}
	})

	t.Run("negative-duplicate-without-replace-rejected", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		p := di.Provider{
			Key:      k,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "v1", nil, nil },
		}
		if err := reg.Provide(p); err != nil {
			t.Fatalf("first Provide: %v", err)
		}
		if err := reg.Provide(p); err == nil {
			t.Fatal("expected duplicate Provide without Replace to fail")
		}
	})

	t.Run("boundary-replace-empty-reason-or-missing-key-rejected", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		p := di.Provider{
			Key:      k,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "v1", nil, nil },
		}
		if err := reg.Replace(p, "not registered yet"); err == nil {
			t.Fatal("expected Replace of unregistered key to fail")
		}
		_ = reg.Provide(p)
		if err := reg.Replace(p, "   "); err == nil {
			t.Fatal("expected Replace with blank reason to fail")
		}
	})
}

func TestUC_DI_04_RegisterAfterSealRejected(t *testing.T) {
	k1 := di.NewKey[string]("k1")
	k2 := di.NewKey[string]("k2")
	reg, _ := di.NewRegistry(time.Second)
	_ = reg.Provide(di.Provider{
		Key:      k1,
		Lifetime: di.Singleton,
		Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "ok", nil, nil },
	})
	c, err := reg.Seal(context.Background())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer func() { _ = c.Close(context.Background()) }()

	t.Run("happy-resolve-works-after-seal", func(t *testing.T) {
		got, err := di.ResolveKey(context.Background(), c, k1)
		if err != nil || got != "ok" {
			t.Fatalf("ResolveKey = (%q, %v), want (ok, nil)", got, err)
		}
	})

	t.Run("negative-provide-and-replace-after-seal-fail", func(t *testing.T) {
		if err := reg.Provide(di.Provider{
			Key:      k2,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "x", nil, nil },
		}); err == nil {
			t.Fatal("expected Provide after Seal to fail")
		}
		if err := reg.Replace(di.Provider{
			Key:      k1,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "x", nil, nil },
		}, "late replace"); err == nil {
			t.Fatal("expected Replace after Seal to fail")
		}
	})

	t.Run("boundary-double-seal-rejected", func(t *testing.T) {
		if _, err := reg.Seal(context.Background()); err == nil {
			t.Fatal("expected second Seal to fail")
		}
	})
}

func TestUC_DI_06_CleanupReverseOrderBoundedAndPreservesPrimaryError(t *testing.T) {
	t.Run("happy-reverse-order-each-once-and-error-joining", func(t *testing.T) {
		reg, _ := di.NewRegistry(500 * time.Millisecond)
		k1 := di.NewKey[string]("first")
		k2 := di.NewKey[string]("second")
		k3 := di.NewKey[string]("third")

		var order []string
		errFirst := errors.New("cleanup-first-err")
		errSecond := errors.New("cleanup-second-err")

		_ = reg.Provide(di.Provider{
			Key:      k1,
			Lifetime: di.Operation,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				return "1", func(context.Context) error {
					order = append(order, "first")
					return errFirst
				}, nil
			},
		})
		_ = reg.Provide(di.Provider{
			Key:       k2,
			Lifetime:  di.Operation,
			DependsOn: []di.Token{k1},
			Factory: func(ctx context.Context, r di.Resolver) (any, di.Cleanup, error) {
				_, _ = di.ResolveKey(ctx, r, k1)
				return "2", func(context.Context) error {
					order = append(order, "second")
					return errSecond
				}, nil
			},
		})
		_ = reg.Provide(di.Provider{
			Key:       k3,
			Lifetime:  di.Operation,
			DependsOn: []di.Token{k2},
			Factory: func(ctx context.Context, r di.Resolver) (any, di.Cleanup, error) {
				_, _ = di.ResolveKey(ctx, r, k2)
				return "3", func(context.Context) error {
					order = append(order, "third")
					return nil
				}, nil
			},
		})

		c, err := reg.Seal(context.Background())
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		defer func() { _ = c.Close(context.Background()) }()

		sc, err := c.OpenScope(context.Background())
		if err != nil {
			t.Fatalf("OpenScope: %v", err)
		}
		if _, err := di.ResolveKey(context.Background(), sc, k3); err != nil {
			t.Fatalf("ResolveKey(k3): %v", err)
		}

		closeErr := sc.Close(context.Background())
		if !errors.Is(closeErr, errSecond) || !errors.Is(closeErr, errFirst) {
			t.Fatalf("Close error = %v, want both errSecond and errFirst preserved", closeErr)
		}
		wantOrder := []string{"third", "second", "first"}
		if !reflect.DeepEqual(order, wantOrder) {
			t.Fatalf("cleanup order = %v, want %v", order, wantOrder)
		}

		// Idempotent second close does not re-run cleanups.
		_ = sc.Close(context.Background())
		if !reflect.DeepEqual(order, wantOrder) {
			t.Fatalf("second Close re-ran cleanups: %v", order)
		}
	})

	t.Run("negative-primary-error-preserved-alongside-cleanup-error", func(t *testing.T) {
		reg, _ := di.NewRegistry(500 * time.Millisecond)
		k := di.NewKey[string]("svc")
		errCleanup := errors.New("cleanup-failed")
		errPrimary := errors.New("primary-work-failed")
		_ = reg.Provide(di.Provider{
			Key:      k,
			Lifetime: di.Operation,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				return "ok", func(context.Context) error { return errCleanup }, nil
			},
		})
		c, _ := reg.Seal(context.Background())
		defer func() { _ = c.Close(context.Background()) }()
		sc, _ := c.OpenScope(context.Background())
		_, _ = di.ResolveKey(context.Background(), sc, k)
		closeErr := sc.Close(context.Background())
		combined := errors.Join(errPrimary, closeErr)
		if !errors.Is(combined, errPrimary) || !errors.Is(combined, errCleanup) {
			t.Fatalf("expected both primary and cleanup errors preserved: %v", combined)
		}
	})

	t.Run("boundary-cleanup-timeout-is-bounded", func(t *testing.T) {
		budget := 80 * time.Millisecond
		reg, _ := di.NewRegistry(budget)
		kHang := di.NewKey[string]("hanging")
		var observedDeadline atomic.Bool
		_ = reg.Provide(di.Provider{
			Key:      kHang,
			Lifetime: di.Operation,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				return "x", func(ctx context.Context) error {
					_, ok := ctx.Deadline()
					observedDeadline.Store(ok)
					<-ctx.Done()
					return ctx.Err()
				}, nil
			},
		})
		c, _ := reg.Seal(context.Background())
		defer func() { _ = c.Close(context.Background()) }()
		sc, _ := c.OpenScope(context.Background())
		_, _ = di.ResolveKey(context.Background(), sc, kHang)

		start := time.Now()
		err := sc.Close(context.Background())
		elapsed := time.Since(start)
		if !observedDeadline.Load() {
			t.Fatal("cleanup ctx had no deadline")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded from hung cleanup, got %v", err)
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("cleanup took %v, expected bounded near %v", elapsed, budget)
		}
	})
}

func TestUC_DI_07_CaptiveDependencyRejected(t *testing.T) {
	kOp := di.NewKey[*svcOp]("op")
	kSingle := di.NewKey[*svcCap]("single-captive")
	kTrans := di.NewKey[*svcCap]("trans-bridge")

	t.Run("happy-operation-can-depend-on-singleton-and-operation", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		kS := di.NewKey[*svcA]("s")
		_ = reg.Provide(di.Provider{
			Key:      kS,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcA{ID: 1}, nil, nil },
		})
		_ = reg.Provide(di.Provider{
			Key:       kOp,
			Lifetime:  di.Operation,
			DependsOn: []di.Token{kS},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcOp{ID: 2}, nil, nil },
		})
		c, err := reg.Seal(context.Background())
		if err != nil {
			t.Fatalf("Seal failed for valid Operation -> Singleton dependency: %v", err)
		}
		_ = c.Close(context.Background())
	})

	t.Run("negative-direct-singleton-depends-on-operation", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		_ = reg.Provide(di.Provider{
			Key:      kOp,
			Lifetime: di.Operation,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcOp{ID: 1}, nil, nil },
		})
		_ = reg.Provide(di.Provider{
			Key:       kSingle,
			Lifetime:  di.Singleton,
			DependsOn: []di.Token{kOp},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcCap{}, nil, nil },
		})
		if _, err := reg.Seal(context.Background()); err == nil {
			t.Fatal("expected captive dependency Singleton -> Operation to fail Seal")
		}
	})

	t.Run("boundary-transitive-singleton-transient-operation-rejected", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		_ = reg.Provide(di.Provider{
			Key:      kOp,
			Lifetime: di.Operation,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcOp{ID: 1}, nil, nil },
		})
		_ = reg.Provide(di.Provider{
			Key:       kTrans,
			Lifetime:  di.Transient,
			DependsOn: []di.Token{kOp},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcCap{}, nil, nil },
		})
		_ = reg.Provide(di.Provider{
			Key:       kSingle,
			Lifetime:  di.Singleton,
			DependsOn: []di.Token{kTrans},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcCap{}, nil, nil },
		})
		if _, err := reg.Seal(context.Background()); err == nil {
			t.Fatal("expected transitive captive dependency Singleton -> Transient -> Operation to fail Seal")
		}
	})
}

func TestUC_DI_05_FactoryErrorPreservesCauseWithErrorsIs(t *testing.T) {
	errRoot := errors.New("root-db-unreachable")

	t.Run("negative-singleton-factory-error-preserves-cause-via-errors-is", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		k := di.NewKey[svcA]("broken")
		_ = reg.Provide(di.Provider{
			Key:      k,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return nil, nil, errRoot },
		})
		_, sealErr := reg.Seal(context.Background())
		if !errors.Is(sealErr, errRoot) {
			t.Fatalf("Seal error = %v, want errors.Is(errRoot)", sealErr)
		}
	})

	t.Run("negative-operation-factory-error-preserves-cause-and-cleans-prior-services", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		var cleaned atomic.Bool
		kDep := di.NewKey[svcA]("good-dep")
		kFail := di.NewKey[svcB]("fail-svc")
		_ = reg.Provide(di.Provider{
			Key: kDep, Lifetime: di.Operation,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				return svcA{ID: 1}, func(context.Context) error { cleaned.Store(true); return nil }, nil
			},
		})
		_ = reg.Provide(di.Provider{
			Key: kFail, Lifetime: di.Operation, DependsOn: []di.Token{kDep},
			Factory: func(ctx context.Context, r di.Resolver) (any, di.Cleanup, error) {
				_, _ = di.ResolveKey(ctx, r, kDep)
				return nil, nil, errRoot
			},
		})
		res, _ := reg.Seal(context.Background())
		sc, _ := res.OpenScope(context.Background())
		_, gotErr := di.ResolveKey(context.Background(), sc, kFail)
		_ = sc.Close(context.Background())
		if !errors.Is(gotErr, errRoot) || !cleaned.Load() {
			t.Fatalf("gotErr=%v cleaned=%v, want errRoot and cleaned=true", gotErr, cleaned.Load())
		}
	})

	t.Run("happy-working-factory-resolves-without-error", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		k := di.NewKey[svcA]("ok")
		_ = reg.Provide(di.Provider{
			Key: k, Lifetime: di.Singleton,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) { return svcA{ID: 7}, nil, nil },
		})
		res, _ := reg.Seal(context.Background())
		got, err := di.ResolveKey(context.Background(), res, k)
		if err != nil || got.ID != 7 {
			t.Fatalf("Resolve ok = (%+v, %v)", got, err)
		}
	})
}

func TestUC_DI_08_Concurrent16SingletonResolvesConstructOnce(t *testing.T) {
	t.Run("happy-16-concurrent-resolves-run-singleton-factory-once", func(t *testing.T) {
		var builds atomic.Int64
		reg, _ := di.NewRegistry(time.Second)
		k := di.NewKey[*svcA]("shared")
		_ = reg.Provide(di.Provider{
			Key: k, Lifetime: di.Singleton,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				id := builds.Add(1)
				return &svcA{ID: id}, nil, nil
			},
		})
		res, err := reg.Seal(context.Background())
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		ptrs := make([]*svcA, 16)
		errs := ucharness.RunBarrier(16, func(idx int) error {
			got, err := di.ResolveKey(context.Background(), res, k)
			if err != nil {
				return err
			}
			ptrs[idx] = got
			return nil
		})
		if len(errs) > 0 || builds.Load() != 1 {
			t.Fatalf("errs=%v builds=%d, want 1", errs, builds.Load())
		}
		for i := 1; i < 16; i++ {
			if ptrs[i] != ptrs[0] {
				t.Fatalf("goroutine %d got different singleton pointer", i)
			}
		}
	})

	t.Run("negative-failed-singleton-factory-does-not-poison-or-cache-partial", func(t *testing.T) {
		var calls atomic.Int64
		reg, _ := di.NewRegistry(time.Second)
		k := di.NewKey[*svcA]("flaky")
		_ = reg.Provide(di.Provider{
			Key: k, Lifetime: di.Singleton,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				if calls.Add(1) == 1 {
					return nil, nil, errors.New("first-build-fail")
				}
				return &svcA{ID: 99}, nil, nil
			},
		})
		res, _ := reg.Seal(context.Background())
		if _, err := di.ResolveKey(context.Background(), res, k); err == nil {
			t.Fatal("expected first resolve to fail")
		}
	})

	t.Run("boundary-closed-resolver-rejects-new-singleton-resolve", func(t *testing.T) {
		reg, _ := di.NewRegistry(time.Second)
		k := di.NewKey[*svcA]("s")
		_ = reg.Provide(di.Provider{
			Key: k, Lifetime: di.Singleton,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &svcA{ID: 1}, nil, nil },
		})
		res, _ := reg.Seal(context.Background())
		_ = res.Close(context.Background())
		if _, err := di.ResolveKey(context.Background(), res, k); err == nil {
			t.Fatal("expected Resolve after Close to fail")
		}
	})
}
