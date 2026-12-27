package scopecatalog_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

func setupCatalogDB(t *testing.T) (*sql.DB, dbport.Dialect, uow.UnitOfWorkManager, *scope.Registry) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath, MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"tenant": tenancydb.MigrationsFor(dbport.EngineSQLite),
		"scope":  migration.ScopeMigrationsFor(dbport.EngineSQLite),
	})
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "scope", DependsOn: []string{"tenant"}, Directory: "scope"},
	}
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 3100001, 5000000)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("migration.Apply: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatalf("scope.NewRegistry: %v", err)
	}
	return db, dbport.SQLiteDialect, mgr, reg
}

func TestCatalogLifecycleRollbackAndIsolation(t *testing.T) {
	db, dialect, mgr, reg := setupCatalogDB(t)
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	projRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-1"}
	otherRef := scope.ScopeRef{TenantID: "t-beta", Kind: "harbor.project", ID: "proj-1"}

	// Rollback leaves zero rows.
	sentinel := errors.New("abort")
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := scopecatalog.Register(txCtx, dialect, projRef); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if _, err := scopecatalog.GetStateVersionWithDB(context.Background(), db, dialect, projRef); !errors.Is(err, scopecatalog.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after rollback, got %v", err)
	}

	// Register, ensure idempotency, bump, state change.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := scopecatalog.Register(txCtx, dialect, projRef); err != nil {
			return err
		}
		if err := scopecatalog.Ensure(txCtx, dialect, projRef); err != nil {
			return err
		}
		v, err := scopecatalog.BumpVersion(txCtx, dialect, projRef)
		if err != nil || v != 2 {
			t.Fatalf("BumpVersion = (%d, %v), want (2, nil)", v, err)
		}
		v, err = scopecatalog.SetState(txCtx, dialect, projRef, scopecatalog.StateSuspended)
		if err != nil || v != 3 {
			t.Fatalf("SetState = (%d, %v), want (3, nil)", v, err)
		}
		rec, err := scopecatalog.GetStateVersion(txCtx, dialect, projRef)
		if err != nil || rec.State != scopecatalog.StateSuspended || rec.Version != 3 {
			t.Fatalf("GetStateVersion = (%+v, %v)", rec, err)
		}
		// Prefer active UOW executor inside GetStateVersionWithDB (no SQLite deadlock).
		rec2, err := scopecatalog.GetStateVersionWithDB(txCtx, db, dialect, projRef)
		if err != nil || rec2 != rec {
			t.Fatalf("GetStateVersionWithDB inside UOW = (%+v, %v)", rec2, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("commit UOW: %v", err)
	}

	// Duplicate register returns ErrConflict in its own transaction.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return scopecatalog.Register(txCtx, dialect, projRef)
	})
	if !errors.Is(err, scopecatalog.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate register, got %v", err)
	}

	// Cross-tenant register returns ErrDenied.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return scopecatalog.Register(txCtx, dialect, otherRef)
	})
	if !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for cross-tenant register, got %v", err)
	}

	// Invalid arguments / outside UOW fail closed.
	if err := scopecatalog.Register(ctx, dialect, projRef); err == nil {
		t.Fatal("expected error outside UOW")
	}
	if _, err := scopecatalog.SetState(ctx, dialect, projRef, "bogus"); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad state, got %v", err)
	}
	missing := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "missing"}
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := scopecatalog.BumpVersion(txCtx, dialect, missing); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("BumpVersion(missing) = %v, want ErrNotFound", err)
		}
		if _, err := scopecatalog.SetState(txCtx, dialect, missing, scopecatalog.StateArchived); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("SetState(missing) = %v, want ErrNotFound", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("missing checks UOW: %v", err)
	}

	kinds, err := scopecatalog.ListKinds(context.Background(), db, dialect)
	if err != nil || !slices.Equal(kinds, []string{"harbor.project"}) {
		t.Fatalf("ListKinds = (%v, %v), want [harbor.project]", kinds, err)
	}
	pgMigs := scopecatalog.MigrationsFor(dbport.EnginePostgres)
	entries, err := fs.ReadDir(pgMigs, ".")
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 PG migration, got %v, %v", entries, err)
	}
	sqliteMigs := scopecatalog.MigrationsFor(dbport.EngineSQLite)
	entries, err = fs.ReadDir(sqliteMigs, ".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected 0 SQLite migrations, got %v, %v", entries, err)
	}
}
