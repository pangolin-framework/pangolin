package scopecatalog_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestScopeCatalogCoverageEdgeCases(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "sc_cov.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
	}), 0, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "scope", Directory: "scope"}}); err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	ref := scope.ScopeRef{TenantID: "t1", Kind: "proj", ID: "p1"}
	foreign := scope.ScopeRef{TenantID: "t2", Kind: "proj", ID: "p1"}

	if entries, err := fs.ReadDir(scopecatalog.MigrationsFor(dbport.EnginePostgres), "."); err != nil || len(entries) != 1 {
		t.Fatalf("pg migrations: %v %v", entries, err)
	}
	if err := scopecatalog.RegisterWithState(aCtx, dbport.SQLiteDialect, ref, "bogus"); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if err := scopecatalog.Register(aCtx, dbport.SQLiteDialect, foreign); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := scopecatalog.Ensure(aCtx, dbport.SQLiteDialect, ref); err == nil {
		t.Fatal("Ensure outside UOW must fail")
	}
	if _, err := scopecatalog.SetState(aCtx, dbport.SQLiteDialect, ref, "bogus"); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.GetStateVersion(aCtx, dbport.SQLiteDialect, ref); err == nil {
		t.Fatal("GetStateVersion outside UOW must fail")
	}
	if _, err := scopecatalog.GetStateVersionWithDB(aCtx, nil, dbport.SQLiteDialect, ref); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.ListKinds(ctx, nil, dbport.SQLiteDialect); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := scopecatalog.SetState(uCtx, dbport.SQLiteDialect, ref, scopecatalog.StateSuspended); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("SetState missing = %v", err)
		}
		if _, err := scopecatalog.BumpVersion(uCtx, dbport.SQLiteDialect, ref); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("BumpVersion missing = %v", err)
		}
		if err := scopecatalog.Ensure(uCtx, dbport.SQLiteDialect, ref); err != nil {
			return err
		}
		if ver, err := scopecatalog.SetState(uCtx, dbport.SQLiteDialect, ref, scopecatalog.StateSuspended); err != nil || ver != 2 {
			t.Fatalf("SetState = (%d, %v)", ver, err)
		}
		// Ensure must NOT reset suspended state or version.
		if err := scopecatalog.Ensure(uCtx, dbport.SQLiteDialect, ref); err != nil {
			return err
		}
		rec, err := scopecatalog.GetStateVersion(uCtx, dbport.SQLiteDialect, ref)
		if err != nil || rec.State != scopecatalog.StateSuspended || rec.Version != 2 {
			t.Fatalf("GetStateVersion after Ensure = (%+v, %v)", rec, err)
		}
		rec2, err := scopecatalog.GetStateVersionWithDB(uCtx, res.Pool(), dbport.SQLiteDialect, ref)
		if err != nil || rec2.Version != 2 {
			t.Fatalf("GetStateVersionWithDB inside UOW = (%+v, %v)", rec2, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scopecatalog.GetStateVersionWithDB(aCtx, res.Pool(), dbport.SQLiteDialect, scope.ScopeRef{TenantID: "t1", Kind: "proj", ID: "missing"}); !errors.Is(err, scopecatalog.ErrNotFound) {
		t.Fatal(err)
	}
	kinds, err := scopecatalog.ListKinds(ctx, res.Pool(), dbport.SQLiteDialect)
	if err != nil || len(kinds) != 1 || kinds[0] != "proj" {
		t.Fatalf("ListKinds = (%v, %v)", kinds, err)
	}
	// Duplicate Register & SQL error branches push full error-path coverage.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return scopecatalog.Register(uCtx, dbport.SQLiteDialect, ref)
	}); !errors.Is(err, scopecatalog.ErrConflict) {
		t.Fatalf("dup Register = %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		ver, err := scopecatalog.BumpVersion(uCtx, dbport.SQLiteDialect, ref)
		if err != nil || ver != 3 {
			t.Fatalf("BumpVersion = (%d, %v)", ver, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := scopecatalog.GetStateVersionWithDB(aCtx, res.Pool(), dbport.SQLiteDialect, foreign); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := scopecatalog.RegisterWithState(ctx, dbport.SQLiteDialect, ref, scopecatalog.StateActive); err == nil {
		t.Fatal("Register outside UOW should fail")
	}
	if _, err := scopecatalog.SetState(ctx, dbport.SQLiteDialect, ref, scopecatalog.StateActive); err == nil {
		t.Fatal("SetState outside UOW should fail")
	}
	if _, err := scopecatalog.BumpVersion(ctx, dbport.SQLiteDialect, ref); err == nil {
		t.Fatal("BumpVersion outside UOW should fail")
	}
	// Drop table to exercise SQL error branches in Register/Ensure/SetState/BumpVersion/GetStateVersion.
	if _, err := res.Pool().ExecContext(ctx, `DROP TABLE pangolin_resource_scopes`); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(context.Context) error{
		func(uCtx context.Context) error { return scopecatalog.Register(uCtx, dbport.SQLiteDialect, ref) },
		func(uCtx context.Context) error { return scopecatalog.Ensure(uCtx, dbport.SQLiteDialect, ref) },
		func(uCtx context.Context) error { _, e := scopecatalog.SetState(uCtx, dbport.SQLiteDialect, ref, scopecatalog.StateActive); return e },
		func(uCtx context.Context) error { _, e := scopecatalog.BumpVersion(uCtx, dbport.SQLiteDialect, ref); return e },
		func(uCtx context.Context) error { _, e := scopecatalog.GetStateVersion(uCtx, dbport.SQLiteDialect, ref); return e },
	} {
		if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn); err == nil {
			t.Fatal("expected SQL error after dropping table")
		}
	}
	// Invalid ref exercises checkTenantMatch & nil ctx checks.
	if err := scopecatalog.Register(aCtx, dbport.SQLiteDialect, scope.ScopeRef{}); err == nil {
		t.Fatal("expected invalid ref error")
	}
	if err := scopecatalog.Ensure(nil, dbport.SQLiteDialect, ref); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.BumpVersion(nil, dbport.SQLiteDialect, ref); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.GetStateVersion(nil, dbport.SQLiteDialect, ref); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.GetStateVersionWithDB(nil, res.Pool(), dbport.SQLiteDialect, ref); !errors.Is(err, scopecatalog.ErrInvalid) {
		t.Fatal(err)
	}
	if err := scopecatalog.Ensure(aCtx, dbport.SQLiteDialect, foreign); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.SetState(aCtx, dbport.SQLiteDialect, foreign, scopecatalog.StateActive); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.BumpVersion(aCtx, dbport.SQLiteDialect, foreign); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := scopecatalog.GetStateVersion(aCtx, dbport.SQLiteDialect, foreign); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	_ = res.Pool().Close()
	if _, err := scopecatalog.ListKinds(ctx, res.Pool(), dbport.SQLiteDialect); err == nil {
		t.Fatal("ListKinds on closed DB should fail")
	}
	if _, err := scopecatalog.GetStateVersionWithDB(ctx, res.Pool(), dbport.SQLiteDialect, ref); err == nil {
		t.Fatal("GetStateVersionWithDB on closed DB should fail")
	}
	// Check non-postgres MigrationsFor returns empty FS.
	if entries, err := fs.ReadDir(scopecatalog.MigrationsFor(dbport.EngineSQLite), "."); err != nil || len(entries) != 0 {
		t.Fatalf("sqlite migrations should be empty: %v %v", entries, err)
	}
}
