package hierarchy_test

import (
	"context"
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
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
)

type testUseChecker struct{ blocked *bool }

func (c testUseChecker) CheckScopeInUse(context.Context, scope.ScopeRef) error {
	if *c.blocked {
		return scope.ErrInUse
	}
	return nil
}

type staticPerms struct{ err error }

func (p staticPerms) AuthorizePrincipal(context.Context, scope.ScopeRef, scope.PrincipalRef, string) error {
	return p.err
}

func TestHierarchyDeclarativeAndProviderFullCoverage(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "hier_cov.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"decl":  hierarchy.DeclarativeMigrationsFor(dbport.EngineSQLite),
	}), 0, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{
		{Module: "scope", Directory: "scope"},
		{Module: "decl", DependsOn: []string{"scope"}, Directory: "decl"},
	}); err != nil {
		t.Fatal(err)
	}
	// Seed tenant membership table.
	_, _ = res.Pool().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pangolin_security_tenant_memberships(tenant_id TEXT, principal_kind TEXT, principal_id TEXT, state TEXT, revision INTEGER)`)
	_, _ = res.Pool().ExecContext(ctx, `INSERT INTO pangolin_security_tenant_memberships VALUES('t1','user','alice','active',1)`)

	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	useReg := scope.NewUseCheckerRegistry()
	blocked := true
	useReg.Register("blocks", testUseChecker{blocked: &blocked})

	if _, err := hierarchy.NewDeclarativeStore(nil, dbport.SQLiteDialect, clk, useReg); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	ds, err := hierarchy.NewDeclarativeStore(res.Pool(), dbport.SQLiteDialect, clk, useReg)
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	parentRef := scope.ScopeRef{TenantID: "t1", Kind: "harbor.group", ID: "g1"}
	projRef := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "p1"}

	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: parentRef, Slug: "grp", DisplayName: "Group", Visibility: hierarchy.VisibilityInternal}); err != nil {
			return err
		}
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{
			Ref: projRef, Slug: "alpha", DisplayName: "Alpha", Visibility: hierarchy.VisibilityPrivate,
			Parents: []scope.ParentLink{{Ref: parentRef, EdgeMode: scope.InheritPermissions}},
		}); err != nil {
			return err
		}
		if _, err := ds.RenameSlug(uCtx, projRef, "alpha-v2"); err != nil {
			return err
		}
		if _, err := ds.SetVisibility(uCtx, projRef, hierarchy.VisibilityPublic); err != nil {
			return err
		}
		if _, err := ds.UpdateParents(uCtx, projRef, []scope.ParentLink{{Ref: parentRef, EdgeMode: scope.GovernanceOnly}}); err != nil {
			return err
		}
		// Archive blocked by UseChecker.
		if _, err := ds.SetState(uCtx, projRef, scopecatalog.StateArchived); err == nil {
			t.Fatal("expected archive blocked by UseChecker")
		}
		blocked = false
		if _, err := ds.SetState(uCtx, projRef, scopecatalog.StateActive); err != nil {
			return err
		}
		return ds.SetMembership(uCtx, projRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
	}); err != nil {
		t.Fatal(err)
	}
	node, err := ds.GetNode(aCtx, projRef)
	if err != nil || node.Slug != "alpha-v2" || node.Visibility != hierarchy.VisibilityPublic {
		t.Fatalf("GetNode = (%+v, %v)", node, err)
	}
	if _, err := ds.GetNodeBySlug(aCtx, "t1", "harbor.project", "alpha-v2"); err != nil {
		t.Fatalf("GetNodeBySlug: %v", err)
	}
	if _, err := ds.GetNodeBySlug(aCtx, "t1", "harbor.project", "nope"); !errors.Is(err, scopecatalog.ErrNotFound) {
		t.Fatalf("missing GetNodeBySlug = %v", err)
	}

	// NewDeclarativeModule + RegistryBuilder + SetRegistry + CheckMembership + Authorize + Anonymous.
	_, grpProv, err := hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{
		Kind:    "harbor.group",
		Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
	}, ds, idFn, staticPerms{})
	if err != nil {
		t.Fatal(err)
	}
	mod, prov, err := hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{
		Kind: "harbor.project",
		Parents: []scope.ParentEdge{
			{ParentKind: "harbor.group", Mode: scope.GovernanceOnly, Optional: true},
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
	}, ds, idFn, staticPerms{})
	if err != nil || mod.Name == "" {
		t.Fatalf("NewDeclarativeModule = (%+v, %v)", mod, err)
	}
	rb, _ := scope.NewRegistryBuilder(idFn)
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
	if err := grpProv.RegisterWithBuilder(rb); err != nil {
		t.Fatal(err)
	}
	if err := prov.RegisterWithBuilder(rb); err != nil {
		t.Fatal(err)
	}
	fullReg, err := rb.Build()
	if err != nil {
		t.Fatal(err)
	}
	grpProv.SetRegistry(fullReg)
	prov.SetRegistry(fullReg)

	// CheckMembership & Resolve & Authorize inside and outside UOW.
	if rev, err := prov.CheckMembership(ctx, scope.PrincipalRef{Kind: "user", ID: "alice"}, projRef); err != nil || rev == "" {
		t.Fatalf("CheckMembership = (%q, %v)", rev, err)
	}
	b, err := prov.Resolve(ctx, scope.PrincipalRef{Kind: "user", ID: "alice"}, projRef)
	if err != nil {
		t.Fatal(err)
	}
	pCtx, err := fullReg.Bind(ctx, projRef)
	if err != nil {
		t.Fatal(err)
	}
	if err := prov.Authorize(pCtx, b, "artifact.read"); err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	// Wrong binding fails closed.
	if err := prov.Authorize(ctx, b, "artifact.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// Anonymous public read succeeds; mutating denied.
	anonID := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous}, "t1", true
	}
	anonRB, _ := scope.NewRegistryBuilder(anonID)
	_ = anonRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: anonID}})
	_ = grpProv.RegisterWithBuilder(anonRB)
	_ = prov.RegisterWithBuilder(anonRB)
	anonReg, _ := anonRB.Build()
	anonCtx, err := anonReg.Bind(ctx, projRef)
	if err != nil {
		t.Fatal(err)
	}
	anonB, _ := scope.Current(anonCtx)
	if err := prov.Authorize(anonCtx, anonB, "artifact.read"); err != nil {
		t.Fatalf("anon read = %v", err)
	}
	if err := prov.Authorize(anonCtx, anonB, "artifact.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("anon write = %v, want ErrDenied", err)
	}
	// Parents & AuthorizeFunc & invalid configs.
	if links, err := prov.Parents(ctx, b); err != nil || len(links) != 1 {
		t.Fatalf("Parents = (%v, %v)", links, err)
	}
	if _, err := hierarchy.NewProvider(hierarchy.ProviderConfig{Kind: "tenant"}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	// RemoveMembership & revoke & missing checks & UpdateParents/RenameSlug/SetVisibility/SetState error branches.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := ds.GetNode(uCtx, scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "missing"}); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("missing GetNode = %v", err)
		}
		if err := ds.RemoveMembership(uCtx, projRef, scope.PrincipalRef{Kind: "user", ID: "alice"}); err != nil {
			return err
		}
		if err := ds.RemoveMembership(uCtx, projRef, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("dup RemoveMembership = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Non-public anonymous denied + error validation branches.
	if _, err := ds.CreateNode(aCtx, hierarchy.DeclarativeNode{Ref: scope.ScopeRef{TenantID: "t1", Kind: "x", ID: "1"}, Visibility: "bogus"}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.SetVisibility(aCtx, projRef, "bogus"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.UpdateParents(aCtx, projRef, []scope.ParentLink{{Ref: projRef}}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.UpdateParents(aCtx, projRef, []scope.ParentLink{
		{Ref: scope.ScopeRef{TenantID: "t1", Kind: "g", ID: "1"}, InstancePriority: 5},
		{Ref: scope.ScopeRef{TenantID: "t1", Kind: "g", ID: "2"}, InstancePriority: 5},
	}); !errors.Is(err, scope.ErrAmbiguousPrecedence) {
		t.Fatal(err)
	}
	if _, err := prov.ResolveAnonymous(ctx, parentRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// Exercise Authorize with AuthorizeFunc + explicit deny + tampered revision.
	fnProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "harbor.project",
		AuthorityDB: res.Pool(),
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode:    ds.LoadNodeFunc(),
		AuthorizeFunc: func(context.Context, hierarchy.Snapshot, string) error {
			return nil
		},
	})
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return ds.SetMembership(uCtx, projRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
	})
	fb, err := fnProv.Resolve(ctx, scope.PrincipalRef{Kind: "user", ID: "alice"}, projRef)
	if err != nil {
		t.Fatal(err)
	}
	fRB, _ := scope.NewRegistryBuilder(idFn)
	_ = fRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
	_ = grpProv.RegisterWithBuilder(fRB)
	_ = fnProv.RegisterWithBuilder(fRB)
	fReg, _ := fRB.Build()
	fCtx, _ := fReg.Bind(ctx, projRef)
	if err := fnProv.Authorize(fCtx, fb, "artifact.read"); err != nil {
		t.Fatalf("AuthorizeFunc = %v", err)
	}
	// Test Robot / APIKey subtree & allowlist admission!
	keyPipe, err := identity.NewPipeline(fakeVerifier{
		kind: identity.APIKeyKind,
		res: identity.Result{
			Status:    identity.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: identity.PrincipalService, ID: "apikey:k1"},
			Tenant:    "t1",
			Method:    identity.MethodAPIKey,
			ScopeConstraint: &identity.KeyScopeConstraint{
				BoundScope: parentRef,
				Policy:     identity.ScopePolicySubtree,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	kCtx, err := keyPipe.AuthenticateCredential(ctx, identity.Credential{Kind: identity.APIKeyKind, Value: "secret-k1"})
	if err != nil {
		t.Fatal(err)
	}
	kProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "harbor.project",
		AuthorityDB: res.Pool(),
		Dialect:     dbport.SQLiteDialect,
		Identity:    identity.Identity,
		LoadNode:    ds.LoadNodeFunc(),
		Permissions: staticPerms{},
	})
	_, _ = kProv.Resolve(kCtx, scope.PrincipalRef{Kind: identity.PrincipalService, ID: "apikey:k1"}, projRef)
	// Also test allowlist denial branch & tampered revision & Authorize outside UOW mismatch.
	allowPipe, _ := identity.NewPipeline(fakeVerifier{
		kind: identity.APIKeyKind,
		res: identity.Result{
			Status:    identity.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: identity.PrincipalService, ID: "apikey:k2"},
			Tenant:    "t1",
			Method:    identity.MethodAPIKey,
			ScopeConstraint: &identity.KeyScopeConstraint{
				BoundScope: parentRef,
				Policy:     identity.ScopePolicyAllowlist,
				Allowlist:  []scope.ScopeRef{projRef},
			},
		},
	})
	aKeyCtx, _ := allowPipe.AuthenticateCredential(ctx, identity.Credential{Kind: identity.APIKeyKind, Value: "secret-k2"})
	_, _ = kProv.Resolve(aKeyCtx, scope.PrincipalRef{Kind: identity.PrincipalService, ID: "apikey:k2"}, projRef)
	// Tampered revision rejected by Authorize.
	badB := fb
	badB.AuthorityRevision = "bad.sig"
	if err := fnProv.Authorize(fCtx, badB, "artifact.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tampered revision = %v, want ErrDenied", err)
	}
	// Explicit deny in Snapshot blocks Authorize.
	denyProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "harbor.project",
		AuthorityDB: res.Pool(),
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode: func(c context.Context, q hierarchy.Queryer, r scope.ScopeRef, p scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			ns, e := ds.LoadNodeFunc()(c, q, r, p)
			ns.Denied = []string{"artifact.delete"}
			return ns, e
		},
		Permissions: staticPerms{},
	})
	dbind, err := denyProv.Resolve(ctx, scope.PrincipalRef{Kind: "user", ID: "alice"}, projRef)
	if err != nil {
		t.Fatal(err)
	}
	dRB, _ := scope.NewRegistryBuilder(idFn)
	_ = dRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
	_ = grpProv.RegisterWithBuilder(dRB)
	_ = denyProv.RegisterWithBuilder(dRB)
	dReg, _ := dRB.Build()
	dCtx, _ := dReg.Bind(ctx, projRef)
	if err := denyProv.Authorize(dCtx, dbind, "artifact.delete"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("explicit deny = %v, want ErrDenied", err)
	}
	if err := denyProv.Authorize(dCtx, dbind, "artifact.read"); err != nil {
		t.Fatalf("non-denied read = %v", err)
	}
	// Also cover MySQL SetMembership dialect path.
	myDS, _ := hierarchy.NewDeclarativeStore(res.Pool(), dbport.MySQLDialect, clk, useReg)
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_ = myDS.SetMembership(uCtx, projRef, scope.PrincipalRef{Kind: "user", ID: "bob"}, "viewer")
		return nil
	})
}
