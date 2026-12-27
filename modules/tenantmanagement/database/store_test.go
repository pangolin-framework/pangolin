package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestTenantManagementStoreSQLiteCRUD(t *testing.T) {
	ctx := context.Background()
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(tmdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	if _, err := tmdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, tm.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tmdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"tm": tmdb.MigrationsFor(dbport.EngineSQLite)}), 4960011, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := tmdb.NewStore(res.Pool(), dbport.SQLiteDialect)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	hCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

	var extra domain.ExtraProperties
	extra.Set("tier", "enterprise")
	tenant := tm.Tenant{
		ID: "t-1", Name: "Acme", NormalizedName: "acme", State: tm.StateActive,
		DSNCiphertext: "ct1", DSNVersion: 1, Extra: extra, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.Insert(uCtx, tenant)
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.Insert(uCtx, tenant)
	}); !errors.Is(err, tm.ErrConflict) {
		t.Fatalf("dup Insert = %v", err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.UpdateName(uCtx, "t-1", "Acme 2", "acme 2", 99, now); !errors.Is(err, tm.ErrConflict) {
			t.Fatalf("stale UpdateName = %v", err)
		}
		if err := st.UpdateName(uCtx, "t-1", "Acme 2", "acme 2", 1, now); err != nil {
			return err
		}
		dsnVer, err := st.UpdateDSN(uCtx, "t-1", "ct2", 2, now)
		if err != nil || dsnVer != 2 {
			t.Fatalf("UpdateDSN = (%d, %v)", dsnVer, err)
		}
		if _, err := st.UpdateDSN(uCtx, "t-1", "ct3", 99, now); !errors.Is(err, tm.ErrConflict) {
			t.Fatalf("stale UpdateDSN = %v", err)
		}
		delAt := now.Add(time.Minute)
		if err := st.UpdateState(uCtx, "t-1", tm.StateDeleted, &delAt, 99, delAt); !errors.Is(err, tm.ErrConflict) {
			t.Fatalf("stale UpdateState = %v", err)
		}
		return st.UpdateState(uCtx, "t-1", tm.StateDeleted, &delAt, 3, delAt)
	}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetByID(ctx, "t-1")
	if err != nil || !ok || got.Name != "Acme 2" || got.DSNVersion != 2 || got.DeletedAt == nil {
		t.Fatalf("GetByID = (%+v, %v, %v)", got, ok, err)
	}
	got2, ok, err := st.GetByNormalizedName(ctx, "acme 2")
	if err != nil || !ok || got2.ID != "t-1" {
		t.Fatalf("GetByNormalizedName = (%+v, %v, %v)", got2, ok, err)
	}
	if _, ok, err := st.GetByID(ctx, "missing"); err != nil || ok {
		t.Fatal(err)
	}
	// Active UOW reads, closed UOW, outside UOW, UpdateName conflict, suspend (nil deletedAt), closed DB.
	var closedCtx context.Context
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if _, ok, err := st.GetByID(uCtx, "t-1"); err != nil || !ok {
			return errors.New("uow GetByID failed")
		}
		if _, ok, err := st.GetByNormalizedName(uCtx, "acme 2"); err != nil || !ok {
			return errors.New("uow GetByNormalizedName failed")
		}
		if err := st.UpdateState(uCtx, "t-1", tm.StateSuspended, nil, 4, now); err != nil {
			return err
		}
		t2 := tenant
		t2.ID = "t-2"
		t2.Name = "Beta"
		t2.NormalizedName = "beta"
		t2.Version = 1
		if err := st.Insert(uCtx, t2); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return st.UpdateName(uCtx, "t-2", "Acme 2", "acme 2", 1, now)
	}); !errors.Is(err, tm.ErrConflict) {
		t.Fatalf("dup UpdateName = %v", err)
	}
	if err := st.Insert(hCtx, tenant); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.UpdateName(hCtx, "t-1", "a", "a", 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.UpdateState(hCtx, "t-1", tm.StateActive, nil, 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.UpdateDSN(hCtx, "t-1", "ct", 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.GetByID(closedCtx, "t-1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	_ = res.Pool().Close()
	if _, _, err := st.GetByID(ctx, "t-1"); err == nil {
		t.Fatal("expected closed DB error")
	}
}
