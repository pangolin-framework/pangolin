package tenantmanagement_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestTenantManagementMultiNodeSharedCacheSync(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm-sync.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tm": tmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := tmdb.NewStore(db, dbport.SQLiteDialect)
	clk := clock.NewSentinelFake()
	sharedCache, _ := kcache.NewMemory(64, clk)

	nodeA, err := tm.NewService(store, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache))
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := tm.NewService(store, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache))
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	hCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})

	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := nodeA.Create(txCtx, "t-1", "Acme", "", domain.ExtraProperties{})
		return cErr
	}); err != nil {
		t.Fatal(err)
	}
	// Warm nodeB cache.
	if _, err := nodeB.CheckActive(ctx, "acme"); err != nil {
		t.Fatalf("nodeB should see active tenant: %v", err)
	}
	// Suspend on nodeA -> nodeB must immediately reject!
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return nodeA.Suspend(txCtx, "t-1", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nodeB.CheckActive(ctx, "acme"); err == nil {
		t.Fatal("nodeB must immediately reject tenant suspended on nodeA via shared cache")
	}
}
