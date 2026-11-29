package seed_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestRunnerOrdersByModuleDAGAndIsolatesTenantsIdempotently(t *testing.T) {
	reg := module.NewRegistry()
	if err := reg.Register(module.Module{Name: "bookstore", Version: "0.2.0", DependsOn: []module.Dependency{{Name: "core", VersionConstraint: "=0.2.0"}}}); err != nil {
		t.Fatalf("register bookstore: %v", err)
	}
	if err := reg.Register(module.Module{Name: "core", Version: "0.2.0"}); err != nil {
		t.Fatalf("register core: %v", err)
	}
	plan, err := reg.Plan()
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "seed.db"),
		MaxOpen: 2,
		Key:     "seed-sqlite",
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	_, err = res.Pool().Exec(`
		CREATE TABLE seeded_items (
			tenant_id TEXT NOT NULL,
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			code TEXT NOT NULL,
			PRIMARY KEY (tenant_id, scope_kind, scope_id, code)
		);
	`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}

	// Binder switches trusted tenant per Target.
	type tenantBinder struct{}
	binder := scope.NewTenantResolver(func(ctx context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "system-seeder", Kind: "service"}, "", true
	})
	_ = binder
	_ = tenantBinder{}

	// Dynamic per-tenant controlled ScopeBinder (simulating host seeding service).
	multiTenantBinder := scopeBinderFunc(func(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
		r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "system-seeder", Kind: "service"}, ref.TenantID, true
		})
		return r.Bind(ctx, ref)
	})

	var orderLog []string
	runner := seed.NewRunner(seed.Options{
		Plan:   &plan,
		Binder: multiTenantBinder,
		UOW:    mgr,
	})

	// Register bookstore BEFORE core to prove DAG ordering wins over registration order.
	if err := runner.Register(seed.Contributor{
		Name:   "bookstore.defaults",
		Module: "bookstore",
		Seed: func(ctx context.Context, target seed.Target) error {
			owner, err := database.CurrentOwner(ctx)
			if err != nil {
				return err
			}
			orderLog = append(orderLog, owner.TenantID+":bookstore")
			exec, err := database.Current(ctx)
			if err != nil {
				return err
			}
			_, err = exec.Exec(ctx, "INSERT OR IGNORE INTO seeded_items VALUES (?, ?, ?, ?)", owner.TenantID, owner.ScopeKind, owner.ScopeID, "book-default")
			return err
		},
	}); err != nil {
		t.Fatalf("register bookstore seed: %v", err)
	}
	if err := runner.Register(seed.Contributor{
		Name:   "core.defaults",
		Module: "core",
		Seed: func(ctx context.Context, target seed.Target) error {
			owner, err := database.CurrentOwner(ctx)
			if err != nil {
				return err
			}
			orderLog = append(orderLog, owner.TenantID+":core")
			exec, err := database.Current(ctx)
			if err != nil {
				return err
			}
			_, err = exec.Exec(ctx, "INSERT OR IGNORE INTO seeded_items VALUES (?, ?, ?, ?)", owner.TenantID, owner.ScopeKind, owner.ScopeID, "core-default")
			return err
		},
	}); err != nil {
		t.Fatalf("register core seed: %v", err)
	}

	targets := []seed.Target{seed.TenantTarget("t-1"), seed.TenantTarget("t-2")}
	report, err := runner.Run(context.Background(), targets...)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if len(report.Steps) != 4 {
		t.Fatalf("expected 4 steps, got %d", len(report.Steps))
	}
	wantOrder := []string{"t-1:core", "t-1:bookstore", "t-2:core", "t-2:bookstore"}
	for i, w := range wantOrder {
		if orderLog[i] != w {
			t.Fatalf("step %d: got %s, want %s (full: %v)", i, orderLog[i], w, orderLog)
		}
	}

	// Idempotent re-run succeeds without duplicating rows.
	if _, err := runner.Run(context.Background(), targets...); err != nil {
		t.Fatalf("idempotent second Run: %v", err)
	}
	var count int
	if err := res.Pool().QueryRow("SELECT COUNT(*) FROM seeded_items").Scan(&count); err != nil {
		t.Fatalf("count seeded_items: %v", err)
	}
	if count != 4 {
		t.Fatalf("expected 4 unique rows across 2 tenants, got %d", count)
	}
}

func TestRunnerValidationAndMissingBinder(t *testing.T) {
	r := seed.NewRunner(seed.Options{ModuleOrder: []string{"core"}})
	if err := r.Register(seed.Contributor{Name: "x", Module: "unknown", Seed: func(context.Context, seed.Target) error { return nil }}); !errors.Is(err, seed.ErrInvalidContributor) {
		t.Fatalf("expected ErrInvalidContributor for unknown module, got %v", err)
	}
	if err := r.Register(seed.Contributor{Name: "a", Module: "core", Seed: func(context.Context, seed.Target) error { return nil }}); err != nil {
		t.Fatalf("register a: %v", err)
	}
	if err := r.Register(seed.Contributor{Name: "a", Module: "core", Seed: func(context.Context, seed.Target) error { return nil }}); !errors.Is(err, seed.ErrDuplicateContributor) {
		t.Fatalf("expected ErrDuplicateContributor, got %v", err)
	}
	if _, err := r.Run(context.Background(), seed.TenantTarget("t-1")); !errors.Is(err, seed.ErrMissingScopeBinder) {
		t.Fatalf("expected ErrMissingScopeBinder, got %v", err)
	}
}

type scopeBinderFunc func(context.Context, scope.ScopeRef) (context.Context, error)

func (f scopeBinderFunc) Bind(ctx context.Context, ref scope.ScopeRef) (context.Context, error) {
	return f(ctx, ref)
}
