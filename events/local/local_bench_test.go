package local_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type benchEvent struct{ ID int }

type benchNoopTx struct{}

func (benchNoopTx) Commit(context.Context) error   { return nil }
func (benchNoopTx) Rollback(context.Context) error { return nil }

type benchLocalRes struct{ bus *local.Bus }

func (r benchLocalRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	ctx, q := r.bus.Attach(ctx)
	return ctx, &benchLocalTx{q: q}, nil
}
func (benchLocalRes) DatabaseKey() string       { return "bench-local" }
func (benchLocalRes) RequiresTransaction() bool { return false }

type benchLocalTx struct {
	benchNoopTx
	q *local.Queue
}

func (t *benchLocalTx) BeforeCommit(ctx context.Context) error {
	return t.q.Drain(ctx, nil)
}

func BenchmarkLocalEventDispatch(b *testing.B) {
	bus, err := local.NewBus(local.Limits{MaxEventsPerUOW: 32, MaxDispatchDepth: 4}, local.Handler{
		Event:    benchEvent{},
		Priority: 1,
		Handle:   func(context.Context, any) error { return nil },
	})
	if err != nil {
		b.Fatal(err)
	}
	mgr, err := uow.NewManager(benchLocalRes{bus: bus}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
	})
	if err != nil {
		b.Fatal(err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u-ev"}, "t-ev", true
	})
	ctx, _ := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t-ev", Kind: "tenant", ID: "t-ev"})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return bus.Enqueue(work, benchEvent{ID: i})
		}); err != nil {
			b.Fatal(err)
		}
	}
}
