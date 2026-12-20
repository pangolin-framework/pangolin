package uow_test

import (
	"context"
	"github.com/pangolin-framework/pangolin/internal/savepoint"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type benchTx struct{}

func (benchTx) Commit(context.Context) error   { return nil }
func (benchTx) Rollback(context.Context) error { return nil }

type benchResource struct{}

func (benchResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, benchTx{}, nil
}
func (benchResource) DatabaseKey() string       { return "bench-db" }
func (benchResource) RequiresTransaction() bool { return false }

func benchBoundContext(b *testing.B) context.Context {
	b.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u-bench"}, "t-bench", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t-bench", Kind: "tenant", ID: "t-bench"})
	if err != nil {
		b.Fatal(err)
	}
	return ctx
}

func newBenchManager(b *testing.B) uow.UnitOfWorkManager {
	b.Helper()
	mgr, err := uow.NewManager(benchResource{}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 8,
	})
	if err != nil {
		b.Fatal(err)
	}
	return mgr
}

func BenchmarkUOWEnterExit(b *testing.B) {
	mgr := newBenchManager(b)
	ctx := benchBoundContext(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error {
			return nil
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUOWNestedRequired(b *testing.B) {
	mgr := newBenchManager(b)
	ctx := benchBoundContext(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
			return mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}, func(context.Context) error {
				return nil
			})
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUOWRequiresNew(b *testing.B) {
	mgr := newBenchManager(b)
	ctx := benchBoundContext(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(outer context.Context) error {
			return mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(context.Context) error {
				return nil
			})
		}); err != nil {
			b.Fatal(err)
		}
	}
}

type benchNested struct{ benchResource }

func (benchNested) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return savepoint.With(ctx, savepoint.Control{
		Execute:   func(context.Context, string) error { return nil },
		Duplicate: func(error) bool { return false },
	}), benchTx{}, nil
}

// Measure manager overhead independently of database round trips.
func BenchmarkUOWSavepoint(b *testing.B) {
	mgr, e := uow.NewManager(benchNested{}, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4})
	if e != nil {
		b.Fatal(e)
	}
	ctx := benchBoundContext(b)
	b.ReportAllocs()
	for b.Loop() {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
			return mgr.Within(c, uow.Options{Propagation: uow.Nested}, func(context.Context) error { return nil })
		}); err != nil {
			b.Fatal(err)
		}
	}
}
