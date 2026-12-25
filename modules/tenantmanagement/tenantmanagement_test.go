package tenantmanagement_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type pubSpy struct{ actions []string }

func (p *pubSpy) PublishProvisionEvent(_ context.Context, action, _ string, _ int64) error {
	p.actions = append(p.actions, action)
	return nil
}

func TestTenantManagementHostOnlyNameReserveCacheAndDSN(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm.db"), MaxOpen: 4})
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
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	mem, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(mem, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, tm.PurposeTenantDSN, keyring.AlgAES256GCM)
	pub := &pubSpy{}

	isHost := false
	svc, err := tm.NewService(store, func(context.Context) bool { return isHost },
		tm.WithClock(clk),
		tm.WithKeyRing(kr),
		tm.WithProvisionPublisher(pub),
	)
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

	// Non-host caller MUST get HOST_ONLY.
	err = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := svc.Create(txCtx, "t-1", "Acme Corp", "postgres://secret", domain.ExtraProperties{})
		return cErr
	})
	if !errors.Is(err, tm.ErrHostOnly) {
		t.Fatalf("non-host Create = %v, want ErrHostOnly", err)
	}

	// UUID-shaped name rejected.
	isHost = true
	err = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := svc.Create(txCtx, "t-1", "11111111-1111-4111-8111-111111111111", "", domain.ExtraProperties{})
		return cErr
	})
	if !errors.Is(err, tm.ErrInvalid) {
		t.Fatalf("UUID tenant name = %v, want ErrInvalid", err)
	}

	// Create tenant with encrypted DSN and negative cache lookup before create.
	if _, found, err := svc.FindByIDOrName(ctx, "acme"); err != nil || found {
		t.Fatalf("pre-create FindByIDOrName = (%v, %v)", found, err)
	}
	var created tm.Tenant
	err = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var cErr error
		created, cErr = svc.Create(txCtx, "t-1", "Acme", "postgres://u:pw@db/acme", domain.ExtraProperties{})
		return cErr
	})
	if err != nil || created.DSNCiphertext == "" || created.DSNCiphertext == "postgres://u:pw@db/acme" {
		t.Fatalf("Create = (%+v, %v)", created, err)
	}
	// Post-commit invalidation immediately exposes newly created tenant.
	got, found, err := svc.FindByIDOrName(ctx, "ACME")
	if err != nil || !found || got.ID != "t-1" {
		t.Fatalf("FindByIDOrName after commit = (%+v, %v, %v)", got, found, err)
	}
	// SoftDelete reserves normalized_name forever (anti-hijack!).
	err = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return svc.SoftDelete(txCtx, "t-1", 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckActive(ctx, "acme"); err == nil {
		t.Fatal("deleted tenant must fail CheckActive")
	}
	err = mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := svc.Create(txCtx, "t-2", "acme", "", domain.ExtraProperties{})
		return cErr
	})
	if !errors.Is(err, tm.ErrConflict) {
		t.Fatalf("hijacking soft-deleted name = %v, want ErrConflict", err)
	}
}
