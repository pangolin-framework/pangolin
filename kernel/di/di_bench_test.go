package di_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
)

type benchSvc struct{ n int }

func BenchmarkDIRegistrationAndSeal(b *testing.B) {
	ctx := context.Background()
	k1 := di.NewKey[*benchSvc]("bench.s1")
	k2 := di.NewKey[*benchSvc]("bench.s2")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reg, err := di.NewRegistry(time.Second)
		if err != nil {
			b.Fatal(err)
		}
		_ = reg.Provide(di.Provider{
			Key:      k1,
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &benchSvc{1}, nil, nil },
		})
		_ = reg.Provide(di.Provider{
			Key:       k2,
			Lifetime:  di.Transient,
			DependsOn: []di.Token{k1},
			Factory:   func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &benchSvc{2}, nil, nil },
		})
		c, err := reg.Seal(ctx)
		if err != nil {
			b.Fatal(err)
		}
		_ = c.Close(ctx)
	}
}

func BenchmarkDISingletonResolve(b *testing.B) {
	ctx := context.Background()
	k := di.NewKey[*benchSvc]("bench.singleton")
	reg, _ := di.NewRegistry(time.Second)
	_ = reg.Provide(di.Provider{
		Key:      k,
		Lifetime: di.Singleton,
		Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &benchSvc{1}, nil, nil },
	})
	c, err := reg.Seal(ctx)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close(ctx)
	if _, err := c.Resolve(ctx, k); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Resolve(ctx, k); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDITransientResolve(b *testing.B) {
	ctx := context.Background()
	k := di.NewKey[*benchSvc]("bench.transient")
	reg, _ := di.NewRegistry(time.Second)
	_ = reg.Provide(di.Provider{
		Key:      k,
		Lifetime: di.Transient,
		Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &benchSvc{1}, nil, nil },
	})
	c, err := reg.Seal(ctx)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close(ctx)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Resolve(ctx, k); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDIOperationScopeResolve(b *testing.B) {
	ctx := context.Background()
	k := di.NewKey[*benchSvc]("bench.op")
	reg, _ := di.NewRegistry(time.Second)
	_ = reg.Provide(di.Provider{
		Key:      k,
		Lifetime: di.Operation,
		Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &benchSvc{1}, nil, nil },
	})
	c, err := reg.Seal(ctx)
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close(ctx)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		op, err := c.OpenScope(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := op.Resolve(ctx, k); err != nil {
			b.Fatal(err)
		}
		_ = op.Close(ctx)
	}
}
