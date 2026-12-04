package database_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func setupBenchEventsSQLite(b *testing.B) (*database.Store, uow.UnitOfWorkManager, context.Context, func()) {
	b.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "events_bench.db")
	res, err := sqlite.Open(sqlite.Config{
		Path:    dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)",
		MaxOpen: 1,
	})
	if err != nil {
		b.Fatal(err)
	}
	sources := migration.JoinFS(map[string]fs.FS{
		"events": database.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(res.Pool(), dbport.SQLiteDialect, sources, 0, 9999999)
	if err != nil {
		b.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "events", Directory: "events"}}); err != nil {
		b.Fatal(err)
	}
	policy := outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, MaxAttempts: 3, RetryInitial: time.Millisecond, RetryMax: time.Second}
	store, err := database.NewBoundedStore(res.Pool(), dbport.SQLiteDialect, policy, database.Capacity{Outbox: 1_000_000, Inbox: 1_000_000})
	if err != nil {
		b.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		b.Fatal(err)
	}
	user := scope.PrincipalRef{Kind: "user", ID: "u-bench"}
	tRes, _ := tenancy.NewResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return user, "t-bench", true
	}, staticTenantAuthority{})
	tCtx, _ := tRes.Resolve(ctx, "", "")
	reg, _ := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority:  staticTenantAuthority{},
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	boundCtx, _ := reg.Bind(tCtx, scope.ScopeRef{TenantID: "t-bench", Kind: "tenant", ID: "t-bench"})
	return store, mgr, boundCtx, func() { _ = res.Pool().Close() }
}

func BenchmarkEventsOutboxAppendSQLite(b *testing.B) {
	store, mgr, boundCtx, cleanup := setupBenchEventsSQLite(b)
	defer cleanup()
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env := distributed.Envelope{
			ID:            fmt.Sprintf("out-%d", i),
			Type:          "order.created",
			SchemaVersion: 1,
			OccurredAt:    now,
			TenantID:      "t-bench",
			ScopeKind:     "tenant",
			ScopeID:       "t-bench",
			Producer:      "orders",
			CorrelationID: "trace-b",
			Payload:       json.RawMessage(`{"n":1}`),
		}
		raw, _ := distributed.Encode(env)
		if err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Append(work, env, raw)
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEventsInboxPersistSQLite(b *testing.B) {
	store, _, _, cleanup := setupBenchEventsSQLite(b)
	defer cleanup()
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env := distributed.Envelope{
			ID:            fmt.Sprintf("in-%d", i),
			Type:          "order.created",
			SchemaVersion: 1,
			OccurredAt:    now,
			TenantID:      "t-bench",
			ScopeKind:     "tenant",
			ScopeID:       "t-bench",
			Producer:      "orders",
			CorrelationID: "trace-b",
			Payload:       json.RawMessage(`{"n":1}`),
		}
		raw, _ := distributed.Encode(env)
		if err := store.Persist(ctx, "grp-bench", env, raw, "orders"); err != nil {
			b.Fatal(err)
		}
	}
}
