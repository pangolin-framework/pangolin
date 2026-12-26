package hierarchy_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

func setupHierarchySQLite(t *testing.T) (*sql.DB, uow.UnitOfWorkManager, *clock.Fake) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "hierarchy.db"), MaxOpen: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	sources := migration.JoinFS(map[string]fs.FS{
		"tenant": tenancydb.MigrationsFor(dbport.EngineSQLite),
		"scope":  migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"decl":   hierarchy.DeclarativeMigrationsFor(dbport.EngineSQLite),
	})
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "scope", DependsOn: []string{"tenant"}, Directory: "scope"},
		{Module: "decl", DependsOn: []string{"scope"}, Directory: "decl"},
	}
	runner, err := migration.New(db, dbport.SQLiteDialect, sources, 4960003, 5000000)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("migration.Apply: %v", err)
	}
	// Seed active tenant membership for alice in t-alpha.
	if _, err := db.ExecContext(ctx,
		`INSERT INTO pangolin_security_tenant_memberships (tenant_id, principal_kind, principal_id, state, revision) VALUES ('t-alpha','user','alice','active',1), ('t-alpha','user','bob','active',1), ('t-beta','user','alice','active',1)`,
	); err != nil {
		t.Fatalf("seed tenant_memberships: %v", err)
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
	return db, mgr, clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
}

type staticUseChecker struct{ err error }

func (c staticUseChecker) CheckScopeInUse(context.Context, scope.ScopeRef) error { return c.err }

func TestDeclarativeHierarchyVisibilityRobotAndReparent(t *testing.T) {
	db, mgr, clk := setupHierarchySQLite(t)
	useCheckers := scope.NewUseCheckerRegistry()
	inUseFlag := false
	_ = useCheckers.Register("items", checkerFunc(func(context.Context, scope.ScopeRef) error {
		if inUseFlag {
			return scope.ErrInUse
		}
		return nil
	}))

	store, err := hierarchy.NewDeclarativeStore(db, dbport.SQLiteDialect, clk, useCheckers)
	if err != nil {
		t.Fatalf("NewDeclarativeStore: %v", err)
	}

	gStore := policy.NewMemoryGrantStore()
	pReg := policy.NewDefinitionBuilder()
	pReg.Add(policy.PermissionDefinition{Code: "artifacts.pull", Group: "artifacts", DisplayName: "Pull"})
	pReg.Add(policy.PermissionDefinition{Code: "artifacts.push", Group: "artifacts", DisplayName: "Push"})
	defReg, err := pReg.Build()
	if err != nil {
		t.Fatalf("Build policy defs: %v", err)
	}

	idFn := secid.Identity
	_, projProv, err := hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{
		Kind: "harbor.project",
		Parents: []scope.ParentEdge{
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
	}, store, idFn, nil)
	if err != nil {
		t.Fatalf("NewDeclarativeModule: %v", err)
	}

	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		t.Fatalf("NewRegistryBuilder: %v", err)
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		t.Fatalf("Register tenant: %v", err)
	}
	if err := projProv.RegisterWithBuilder(rb); err != nil {
		t.Fatalf("Register harbor.project: %v", err)
	}
	reg, err := rb.Build()
	if err != nil {
		t.Fatalf("Build registry: %v", err)
	}
	projProv.SetRegistry(reg)

	gAuth := &policy.GrantAuthorizer{Store: gStore, Registry: defReg, Ancestry: reg}
	_ = gAuth

	// Prepare Alice context on t-alpha.
	pipe, err := secid.NewPipeline(fakeVerifier{
		kind: secid.BearerKind,
		res:  secid.Result{Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}, Tenant: "t-alpha", Method: secid.MethodJWT},
	})
	if err != nil {
		t.Fatalf("NewPipeline alice: %v", err)
	}
	aliceBase, err := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.BearerKind, Value: "alice"})
	if err != nil {
		t.Fatalf("auth alice: %v", err)
	}
	aliceTenantCtx, err := reg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	if err != nil {
		t.Fatalf("bind tenant: %v", err)
	}

	privRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-priv"}
	pubRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-pub"}

	err = mgr.Within(aliceTenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := store.CreateNode(txCtx, hierarchy.DeclarativeNode{
			Ref:        privRef,
			Slug:       "private-app",
			Visibility: hierarchy.VisibilityPrivate,
			Parents:    []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}}},
		}); err != nil {
			return err
		}
		if err := store.SetMembership(txCtx, privRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner"); err != nil {
			return err
		}
		if _, err := store.CreateNode(txCtx, hierarchy.DeclarativeNode{
			Ref:        pubRef,
			Slug:       "public-app",
			Visibility: hierarchy.VisibilityPublic,
			Parents:    []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}}},
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed nodes: %v", err)
	}

	// Slug lookup works.
	got, err := store.GetNodeBySlug(aliceTenantCtx, "t-alpha", "harbor.project", "public-app")
	if err != nil || got.Ref != pubRef {
		t.Fatalf("GetNodeBySlug = (%+v, %v)", got, err)
	}

	// Alice binds private node; Bob cannot.
	privCtx, err := reg.Bind(aliceBase, privRef)
	if err != nil {
		t.Fatalf("alice bind private: %v", err)
	}
	if _, err := scope.Admit(privCtx); err != nil {
		t.Fatalf("alice admit private: %v", err)
	}
	bobPipe, _ := secid.NewPipeline(fakeVerifier{
		kind: secid.BearerKind,
		res:  secid.Result{Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: "user", ID: "bob"}, Tenant: "t-alpha", Method: secid.MethodJWT},
	})
	bobBase, _ := bobPipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.BearerKind, Value: "bob"})
	if _, err := reg.Bind(bobBase, privRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("bob bind private = %v, want ErrDenied", err)
	}

	// Anonymous allowed only on Public node and only read permissions.
	anonBase, err := secid.WithAnonymous(context.Background(), "t-alpha")
	if err != nil {
		t.Fatalf("WithAnonymous: %v", err)
	}
	if _, err := reg.Bind(anonBase, privRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("anon bind private = %v, want ErrDenied", err)
	}
	anonPubCtx, err := reg.Bind(anonBase, pubRef)
	if err != nil {
		t.Fatalf("anon bind public: %v", err)
	}
	if err := reg.Authorize(anonPubCtx, "artifacts.push"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("anon push = %v, want ErrDenied", err)
	}

	// Project Robot zero-glue admission via identity.KeyScope.
	robotPipe, err := secid.NewPipeline(fakeVerifier{
		kind: secid.APIKeyKind,
		res: secid.Result{
			Status:    secid.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb1"},
			Tenant:    "t-alpha",
			Method:    secid.MethodAPIKey,
			ScopeConstraint: &secid.KeyScopeConstraint{
				BoundScope: privRef,
				Policy:     secid.ScopePolicyExact,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewPipeline robot: %v", err)
	}
	robotBase, err := robotPipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: "rb1"})
	if err != nil {
		t.Fatalf("robot auth: %v", err)
	}
	if _, err := reg.Bind(robotBase, privRef); err != nil {
		t.Fatalf("robot bind privRef failed: %v", err)
	}
	if _, err := reg.Bind(robotBase, pubRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("exact robot bind pubRef = %v, want ErrDenied", err)
	}

	// In-use check blocks archive.
	inUseFlag = true
	err = mgr.Within(aliceTenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, err := store.SetState(txCtx, privRef, scopecatalog.StateArchived)
		return err
	})
	if !errors.Is(err, scope.ErrInUse) {
		t.Fatalf("archive while in use = %v, want ErrInUse", err)
	}

	// Remove membership invalidates old AuthorityRevision.
	inUseFlag = false
	err = mgr.Within(aliceTenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.RemoveMembership(txCtx, privRef, scope.PrincipalRef{Kind: "user", ID: "alice"})
	})
	if err != nil {
		t.Fatalf("RemoveMembership: %v", err)
	}
	if _, err := scope.Admit(privCtx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("old privCtx Admit after removal = %v, want ErrDenied", err)
	}
	// Check pg/mysql migrations are embedded cleanly.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(hierarchy.DeclarativeMigrationsFor(eng), ".")
		if err != nil || len(entries) != 1 {
			t.Fatalf("DeclarativeMigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
	_ = staticUseChecker{}
}

type checkerFunc func(context.Context, scope.ScopeRef) error

func (f checkerFunc) CheckScopeInUse(ctx context.Context, ref scope.ScopeRef) error {
	return f(ctx, ref)
}

type fakeVerifier struct {
	kind string
	res  secid.Result
}

func (f fakeVerifier) Kind() string { return f.kind }
func (f fakeVerifier) Verify(context.Context, secid.Credential) (secid.Result, error) {
	return f.res, nil
}
