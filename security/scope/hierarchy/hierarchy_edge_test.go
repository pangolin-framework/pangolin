package hierarchy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
)

type stubTenantAccess struct {
	role string
	err  error
}

func (s stubTenantAccess) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	return s.role, s.err
}

type noopBuilder struct {
	module.Builder
	providers []di.Provider
}

func (b *noopBuilder) Provide(p di.Provider) error {
	b.providers = append(b.providers, p)
	return nil
}

func TestHierarchyDeclarativeEdgeAndErrorPaths(t *testing.T) {
	db, mgr, clk := setupHierarchySQLite(t)
	ctx := context.Background()
	useReg := scope.NewUseCheckerRegistry()
	ds, err := hierarchy.NewDeclarativeStore(db, dbport.SQLiteDialect, clk, useReg)
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	bReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-beta", true
	}, scope.TenantScopeProvider{Identity: func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-beta", true
	}})
	tBetaCtx, _ := bReg.Bind(ctx, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})

	pRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}
	pRef2 := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p2"}
	tRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}

	// CreateNode validation & outside UOW.
	if _, err := ds.CreateNode(aCtx, hierarchy.DeclarativeNode{Ref: scope.ScopeRef{}}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("invalid ref CreateNode = %v", err)
	}
	if _, err := ds.CreateNode(tBetaCtx, hierarchy.DeclarativeNode{Ref: pRef}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant CreateNode = %v", err)
	}
	if _, err := ds.CreateNode(aCtx, hierarchy.DeclarativeNode{Ref: pRef}); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("outside UOW CreateNode = %v", err)
	}
	if _, err := ds.CreateNode(aCtx, hierarchy.DeclarativeNode{
		Ref:     pRef,
		Parents: []scope.ParentLink{{Ref: scope.ScopeRef{}}},
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("invalid parent ref = %v", err)
	}
	if _, err := ds.CreateNode(aCtx, hierarchy.DeclarativeNode{
		Ref:     pRef,
		Parents: []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}}},
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("cross-tenant parent = %v", err)
	}
	if _, err := ds.CreateNode(aCtx, hierarchy.DeclarativeNode{
		Ref:     pRef,
		Parents: []scope.ParentLink{{Ref: tRef}, {Ref: tRef}},
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("duplicate parent = %v", err)
	}

	// Create valid nodes with empty slug and empty visibility (defaults to private).
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		n, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: pRef, Slug: "", Visibility: ""})
		if err != nil || n.Visibility != hierarchy.VisibilityPrivate {
			t.Fatalf("CreateNode default vis = (%+v, %v)", n, err)
		}
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: pRef2, Slug: "slug-two"}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Duplicate CreateNode returns ErrConflict.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: pRef, Slug: "dup"})
		return err
	}); !errors.Is(err, scopecatalog.ErrConflict) {
		t.Fatalf("duplicate CreateNode = %v", err)
	}

	// Read validations & cross-tenant & inside UOW & closed UOW.
	if _, err := ds.GetNode(aCtx, scope.ScopeRef{}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.GetNode(tBetaCtx, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := ds.GetNodeBySlug(aCtx, "", "harbor.project", "x"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.GetNodeBySlug(tBetaCtx, "t-alpha", "harbor.project", "slug-two"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	var closedCtx context.Context
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if _, err := ds.GetNode(uCtx, pRef); err != nil {
			return err
		}
		if _, err := ds.GetNodeBySlug(uCtx, "t-alpha", "harbor.project", "slug-two"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.GetNode(closedCtx, pRef); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW GetNode = %v", err)
	}
	if _, err := ds.GetNodeBySlug(closedCtx, "t-alpha", "harbor.project", "slug-two"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW GetNodeBySlug = %v", err)
	}

	// Outside UOW & invalid arguments for mutators.
	if _, err := ds.UpdateParents(aCtx, pRef, nil); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := ds.RenameSlug(aCtx, scope.ScopeRef{}, "a"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.RenameSlug(aCtx, pRef, "a"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := ds.SetVisibility(aCtx, scope.ScopeRef{}, hierarchy.VisibilityPublic); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.SetVisibility(aCtx, pRef, hierarchy.VisibilityPublic); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := ds.SetState(aCtx, scope.ScopeRef{}, scopecatalog.StateActive); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ds.SetState(aCtx, pRef, scopecatalog.StateActive); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := ds.SetMembership(aCtx, scope.ScopeRef{}, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if err := ds.SetMembership(aCtx, pRef, scope.PrincipalRef{Kind: "bogus", ID: "alice"}, "owner"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if err := ds.SetMembership(aCtx, pRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := ds.RemoveMembership(aCtx, scope.ScopeRef{}, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if err := ds.RemoveMembership(aCtx, pRef, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}

	// RenameSlug conflict & empty slug + missing node in catalog vs catalog-present/node-missing.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := ds.RenameSlug(uCtx, pRef, "slug-two"); !errors.Is(err, scopecatalog.ErrConflict) {
			t.Fatalf("dup RenameSlug = %v", err)
		}
		if _, err := ds.RenameSlug(uCtx, pRef, ""); err != nil {
			return err
		}
		missingRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "cat-only"}
		if err := scopecatalog.Register(uCtx, dbport.SQLiteDialect, missingRef); err != nil {
			return err
		}
		if _, err := ds.UpdateParents(uCtx, missingRef, nil); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("UpdateParents cat-only = %v", err)
		}
		if _, err := ds.RenameSlug(uCtx, missingRef, "new-slug"); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("RenameSlug cat-only = %v", err)
		}
		if _, err := ds.SetVisibility(uCtx, missingRef, hierarchy.VisibilityPublic); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("SetVisibility cat-only = %v", err)
		}
		if _, err := ds.SetState(uCtx, missingRef, scopecatalog.StateSuspended); !errors.Is(err, scopecatalog.ErrNotFound) {
			t.Fatalf("SetState cat-only = %v", err)
		}
		return nil
	}); err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatal(err)
	}

	// ReadOnly UOW fails writable mutators (and marks UOW rollback-only).
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := ds.UpdateParents(uCtx, pRef, nil); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ro UpdateParents = %v", err)
		}
		if _, err := ds.RenameSlug(uCtx, pRef, "x"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ro RenameSlug = %v", err)
		}
		if _, err := ds.SetVisibility(uCtx, pRef, hierarchy.VisibilityPublic); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ro SetVisibility = %v", err)
		}
		if _, err := ds.SetState(uCtx, pRef, scopecatalog.StateActive); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ro SetState = %v", err)
		}
		if err := ds.SetMembership(uCtx, pRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ro SetMembership = %v", err)
		}
		if err := ds.RemoveMembership(uCtx, pRef, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("ro RemoveMembership = %v", err)
		}
		return nil
	}); err != nil && !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatal(err)
	}

	// Corrupt parent_links_json & corrupt timestamps cover decodeParents/finishNodeScan error paths.
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_scopes_nodes SET parent_links_json = '{bad' WHERE scope_id = 'p1'`)
	if _, err := ds.GetNode(aCtx, pRef); err == nil {
		t.Fatal("expected corrupt JSON error")
	}
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_scopes_nodes SET parent_links_json = '[]', created_at = 'not-a-time' WHERE scope_id = 'p1'`)
	if _, err := ds.GetNode(aCtx, pRef); err == nil {
		t.Fatal("expected corrupt created_at error")
	}
	_, _ = db.ExecContext(ctx, `UPDATE pangolin_scopes_nodes SET created_at = '2026-12-25T00:00:00Z', updated_at = 'not-a-time' WHERE scope_id = 'p1'`)
	if _, err := ds.GetNode(aCtx, pRef); err == nil {
		t.Fatal("expected corrupt updated_at error")
	}

	// NewDeclarativeModule errors & DI Configure factory invocation.
	if _, _, err := hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{Kind: "k"}, nil, idFn, nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{Kind: "tenant"}, ds, idFn, nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	mod, modProv, err := hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{Kind: "harbor.project"}, ds, idFn, nil)
	if err != nil {
		t.Fatal(err)
	}
	nb := &noopBuilder{}
	if err := mod.Configure(nb); err != nil || len(nb.providers) != 1 {
		t.Fatalf("mod.Configure = (%d, %v)", len(nb.providers), err)
	}
	gotProv, cleanup, err := nb.providers[0].Factory(ctx, nil)
	if err != nil || cleanup != nil || gotProv != modProv {
		t.Fatalf("DI factory = (%v, %v, %v)", gotProv, cleanup, err)
	}
}

func TestHierarchyProviderEdgeAndQueryerPaths(t *testing.T) {
	db, mgr, clk := setupHierarchySQLite(t)
	ctx := context.Background()
	ds, err := hierarchy.NewDeclarativeStore(db, dbport.SQLiteDialect, clk, scope.NewUseCheckerRegistry())
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	tRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	gRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.group", ID: "g1"}
	gRef2 := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.group", ID: "g2"}
	pRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}

	// NewProvider & RegisterWithBuilder invalid inputs + pinned SigningKey.
	var pinned [32]byte
	pinned[0] = 7
	for _, bad := range []hierarchy.ProviderConfig{
		{Kind: "", LoadNode: ds.LoadNodeFunc()},
		{Kind: "*", LoadNode: ds.LoadNodeFunc()},
		{Kind: " harbor.project ", LoadNode: ds.LoadNodeFunc()},
		{Kind: "tenant", LoadNode: ds.LoadNodeFunc()},
		{Kind: "harbor.project", LoadNode: nil},
	} {
		if _, err := hierarchy.NewProvider(bad); !errors.Is(err, scope.ErrInvalid) {
			t.Fatalf("NewProvider(%+v) = %v, want ErrInvalid", bad.Kind, err)
		}
	}
	var nilProv *hierarchy.Provider
	rb, _ := scope.NewRegistryBuilder(idFn)
	if err := nilProv.RegisterWithBuilder(rb); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilProv.Parents(ctx, scope.ScopeBinding{Ref: pRef}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, tRef)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: gRef, Visibility: hierarchy.VisibilityInternal}); err != nil {
			return err
		}
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: gRef2, Visibility: hierarchy.VisibilityPrivate}); err != nil {
			return err
		}
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{
			Ref:        pRef,
			Visibility: hierarchy.VisibilityPrivate,
			Parents: []scope.ParentLink{
				{Ref: gRef2, EdgeMode: scope.InheritPermissions, InstancePriority: 10},
				{Ref: gRef, EdgeMode: scope.GovernanceOnly, InstancePriority: 20},
				{Ref: tRef, EdgeMode: scope.GovernanceOnly, InstancePriority: 30},
			},
		}); err != nil {
			return err
		}
		return ds.SetMembership(uCtx, pRef, alice, "owner")
	}); err != nil {
		t.Fatal(err)
	}

	// Custom LoadNode invoking BOTH q.QueryRow and q.Query + rows.Close to cover uowQueryer and sqlTxQueryer!
	queryLoad := func(c context.Context, q hierarchy.Queryer, r scope.ScopeRef, p scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
		rows, err := q.Query(c, `SELECT scope_id FROM pangolin_scopes_nodes WHERE tenant_id = ? AND scope_kind = ?`, r.TenantID, r.Kind)
		if err != nil {
			return hierarchy.NodeSnapshot{}, err
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
		}
		rows.Close()
		ns, err := ds.LoadNodeFunc()(c, q, r, p)
		if err != nil {
			return ns, err
		}
		ns.Version += 5 // cover node.Version > catRec.Version
		return ns, nil
	}
	prov, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:                 "harbor.project",
		AllowMultipleParents: true,
		AuthorityDB:          db,
		Dialect:              dbport.SQLiteDialect,
		Identity:             idFn,
		LoadNode:             queryLoad,
		SigningKey:           pinned,
		Parents: []scope.ParentEdge{
			{ParentKind: "harbor.group", Mode: scope.InheritPermissions, Optional: true, Priority: 10},
			{ParentKind: "tenant", Mode: scope.GovernanceOnly, Priority: 20},
		},
		AllowAnonymousPermission: func(perm string) bool { return perm == "custom.view" },
		AuthorizeFunc:            func(context.Context, hierarchy.Snapshot, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prov.RegisterWithBuilder(nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatal(err)
	}

	// Outside UOW -> exercises sqlTxQueryer.Query + sqlTxRows.Close + fallback collectAncestorsAndVerifyActive (no registry)!
	b, err := prov.Resolve(ctx, alice, pRef)
	if err != nil {
		t.Fatalf("Resolve outside UOW: %v", err)
	}
	if links, err := prov.Parents(ctx, b); err != nil || len(links) != 3 {
		t.Fatalf("Parents outside UOW = (%v, %v)", links, err)
	}
	// Inside UOW -> exercises uowQueryer.Query + uowQueryer.QueryRow + Authorize inside active UOW!
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := prov.Parents(uCtx, b); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Cross-tenant bound scope rejected by withQueryer.
	tBetaReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t-beta", true
	}, scope.TenantScopeProvider{Identity: func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t-beta", true
	}})
	tBetaCtx, _ := tBetaReg.Bind(ctx, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	if _, err := prov.Parents(tBetaCtx, b); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant Parents = %v", err)
	}
	// Closed UOW -> ErrAuthorityUnavailable in withQueryer, uow.ErrClosed in Authorize.
	var closedCtx context.Context
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		return nil
	})
	if _, err := prov.Parents(closedCtx, b); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("closed UOW Parents = %v", err)
	}

	// Build full registry with group + project providers and bind pRef.
	grpProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "harbor.group",
		AuthorityDB: db,
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode:    ds.LoadNodeFunc(),
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		Tenants:     stubTenantAccess{role: "member"},
	})
	fullRB, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		t.Fatal(err)
	}
	if err := fullRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		t.Fatal(err)
	}
	if err := grpProv.RegisterWithBuilder(fullRB); err != nil {
		t.Fatal(err)
	}
	if err := prov.RegisterWithBuilder(fullRB); err != nil {
		t.Fatal(err)
	}
	fullReg, err := fullRB.Build()
	if err != nil {
		t.Fatal(err)
	}
	grpProv.SetRegistry(fullReg)
	prov.SetRegistry(fullReg)

	// Non-member user admitted to VisibilityInternal group via Tenants stub!
	if _, err := grpProv.Resolve(ctx, alice, gRef); err != nil {
		t.Fatalf("Tenants stub internal Resolve = %v", err)
	}
	// Tenants stub failure rejects.
	failTenantProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.group", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: idFn,
		LoadNode: ds.LoadNodeFunc(), Tenants: stubTenantAccess{err: scope.ErrDenied},
	})
	if _, err := failTenantProv.Resolve(ctx, alice, gRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Tenants fail Resolve = %v", err)
	}

	// Authorize inside active UOW & outside UOW stale revision & nil/empty/wrong kind.
	pCtx, err := fullReg.Bind(ctx, pRef)
	if err != nil {
		t.Fatal(err)
	}
	pb, _ := scope.Current(pCtx)
	if err := prov.Authorize(nil, pb, "r"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := prov.Authorize(pCtx, pb, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := prov.Authorize(pCtx, scope.ScopeBinding{Ref: gRef}, "r"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// Inside active UOW succeeds without re-reading snapshot.
	if err := mgr.Within(pCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return prov.Authorize(uCtx, pb, "artifact.read")
	}); err != nil {
		t.Fatalf("Authorize in UOW = %v", err)
	}

	// Verify buildSnapshot guards: nil ctx, invalid ref, wrong kind, bad principal, Identity mismatch.
	if _, err := prov.Resolve(nil, alice, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := prov.Resolve(ctx, scope.PrincipalRef{Kind: "user", ID: " alice "}, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := prov.Resolve(ctx, bob, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// Fallback without AuthorityDB outside UOW.
	noDBProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{Kind: "harbor.project", Identity: idFn, LoadNode: ds.LoadNodeFunc()})
	if _, err := noDBProv.Resolve(ctx, alice, pRef); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("nil AuthorityDB = %v", err)
	}
	// Non-SQLite dialect branch in withQueryer (uses RepeatableRead/ReadOnly TxOptions).
	pgProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.PostgresDialect, Identity: idFn, LoadNode: ds.LoadNodeFunc(),
	})
	_, _ = pgProv.Parents(ctx, pb)

	// Robot key scope: exact mismatch, allowlist mismatch, non-ancestor, wrong tenant, and direct member.
	checkRobot := func(sc *secid.KeyScopeConstraint, wantErr error) {
		t.Helper()
		pipe, _ := secid.NewPipeline(fakeVerifier{
			kind: secid.APIKeyKind,
			res: secid.Result{
				Status:          secid.StatusAuthenticated,
				Principal:       scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rk"},
				Tenant:          "t-alpha",
				Method:          secid.MethodAPIKey,
				ScopeConstraint: sc,
			},
		})
		kCtx, _ := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "rk"})
		kp, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
			Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect,
			Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			AuthorizeFunc: func(context.Context, hierarchy.Snapshot, string) error { return nil },
		})
		kp.SetRegistry(fullReg)
		_, err := kp.Resolve(kCtx, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rk"}, pRef)
		if !errors.Is(err, wantErr) {
			t.Fatalf("robot %+v = %v, want %v", sc, err, wantErr)
		}
	}
	checkRobot(&secid.KeyScopeConstraint{BoundScope: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}, Policy: secid.ScopePolicySubtree}, scope.ErrDenied)
	checkRobot(&secid.KeyScopeConstraint{BoundScope: gRef, Policy: secid.ScopePolicyExact}, scope.ErrDenied)
	checkRobot(&secid.KeyScopeConstraint{BoundScope: gRef, Policy: secid.ScopePolicyAllowlist, Allowlist: []scope.ScopeRef{gRef2}}, scope.ErrDenied)
	checkRobot(&secid.KeyScopeConstraint{BoundScope: gRef, Policy: secid.ScopePolicySubtree}, nil)
	checkRobot(&secid.KeyScopeConstraint{BoundScope: gRef, Policy: secid.ScopePolicyAllowlist, Allowlist: []scope.ScopeRef{pRef}}, nil)

	// Missing/suspended parent in catalog rejected (both with registry and fallback).
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, err := ds.SetState(uCtx, gRef, scopecatalog.StateSuspended)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := prov.Resolve(ctx, alice, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("suspended ancestor Resolve = %v", err)
	}
	noRegProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: idFn, LoadNode: ds.LoadNodeFunc(),
	})
	if _, err := noRegProv.Resolve(ctx, alice, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("suspended direct parent fallback = %v", err)
	}

	// Custom AllowAnonymousPermission + closed DB errors.
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, _ = ds.SetState(uCtx, gRef, scopecatalog.StateActive)
		_, _ = ds.SetVisibility(uCtx, pRef, hierarchy.VisibilityPublic)
		return nil
	})
	anonID := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous}, "t-alpha", true
	}
	anonRB, _ := scope.NewRegistryBuilder(anonID)
	_ = anonRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: anonID}})
	_ = grpProv.RegisterWithBuilder(anonRB)
	_ = prov.RegisterWithBuilder(anonRB)
	anonReg, _ := anonRB.Build()
	anonCtx, err := anonReg.Bind(ctx, pRef)
	if err != nil {
		t.Fatal(err)
	}
	anonB, _ := scope.Current(anonCtx)
	if err := prov.Authorize(anonCtx, anonB, "custom.view"); err != nil {
		t.Fatalf("custom anon allow = %v", err)
	}
	if err := prov.Authorize(anonCtx, anonB, "artifact.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("custom anon deny = %v", err)
	}
	// Stale revision outside UOW rejected.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, err := ds.RenameSlug(uCtx, pRef, "renamed-stale")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := prov.Authorize(pCtx, pb, "artifact.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("stale rev Authorize = %v", err)
	}
	// Closed DB fails with ErrAuthorityUnavailable.
	_ = db.Close()
	if _, err := prov.Resolve(ctx, alice, pRef); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("closed DB Resolve = %v", err)
	}
}

type fakeRevProvider struct {
	kind string
	rev  string
}

func (f fakeRevProvider) Kinds() []string { return []string{f.kind} }
func (f fakeRevProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: f.rev}, nil
}
func (f fakeRevProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestHierarchyVerifyAndSnapshotBranches(t *testing.T) {
	db, mgr, clk := setupHierarchySQLite(t)
	ctx := context.Background()
	ds, _ := hierarchy.NewDeclarativeStore(db, dbport.SQLiteDialect, clk, scope.NewUseCheckerRegistry())
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	tRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	pRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "pv1"}
	suspRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "psusp"}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, tRef)

	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: pRef, Visibility: hierarchy.VisibilityPrivate}); err != nil {
			return err
		}
		if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: suspRef, Visibility: hierarchy.VisibilityPrivate}); err != nil {
			return err
		}
		if _, err := ds.SetState(uCtx, suspRef, scopecatalog.StateSuspended); err != nil {
			return err
		}
		return ds.SetMembership(uCtx, pRef, alice, "owner")
	}); err != nil {
		t.Fatal(err)
	}

	var k1, k2 [32]byte
	k1[0], k2[0] = 1, 2
	prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "harbor.project",
		AuthorityDB: db,
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode:    ds.LoadNodeFunc(),
		SigningKey:  k1,
	})
	otherProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "harbor.project",
		AuthorityDB: db,
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode:    ds.LoadNodeFunc(),
		SigningKey:  k2,
	})

	// Authorize rejects malformed revisions (no dot, bad b64 payload, bad b64 sig, wrong HMAC key).
	otherB, err := otherProv.Resolve(ctx, alice, pRef)
	if err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"nodot", "!!!.AAA", "e30.!!!", otherB.AuthorityRevision} {
		rb, _ := scope.NewRegistryBuilder(idFn)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: fakeRevProvider{kind: "harbor.project", rev: rev}})
		tmpReg, _ := rb.Build()
		bCtx, err := tmpReg.Bind(ctx, pRef)
		if err != nil {
			t.Fatal(err)
		}
		bb, _ := scope.Current(bCtx)
		if err := prov.Authorize(bCtx, bb, "artifact.read"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("rev %q Authorize = %v, want ErrDenied", rev, err)
		}
	}

	// Missing node, suspended catalog node, invalid visibility fallback, mismatched node.Ref, unknown tenant member.
	if _, err := prov.Resolve(ctx, alice, scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "nope"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := prov.Resolve(ctx, alice, suspRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := prov.CheckMembership(ctx, alice, suspRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	strangerID := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "stranger"}, "t-alpha", true
	}
	strangerProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: strangerID, LoadNode: ds.LoadNodeFunc(),
	})
	if _, err := strangerProv.Resolve(ctx, scope.PrincipalRef{Kind: "user", ID: "stranger"}, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("stranger Resolve = %v", err)
	}
	mismatchProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: idFn,
		LoadNode: func(c context.Context, q hierarchy.Queryer, r scope.ScopeRef, p scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			ns, e := ds.LoadNodeFunc()(c, q, r, p)
			ns.Ref.ID = "wrong"
			return ns, e
		},
	})
	if _, err := mismatchProv.Resolve(ctx, alice, pRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := mismatchProv.Parents(ctx, scope.ScopeBinding{Ref: pRef}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// Fallback cross-tenant direct parent & missing direct parent in catalog.
	for _, parent := range []scope.ScopeRef{
		{TenantID: "t-beta", Kind: "harbor.group", ID: "g-x"},
		{TenantID: "t-alpha", Kind: "harbor.group", ID: "g-missing"},
	} {
		fp, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
			Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: idFn,
			LoadNode: func(c context.Context, q hierarchy.Queryer, r scope.ScopeRef, p scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
				ns, e := ds.LoadNodeFunc()(c, q, r, p)
				ns.Parents = []scope.ParentLink{{Ref: parent, EdgeMode: scope.GovernanceOnly}}
				return ns, e
			},
		})
		if _, err := fp.Resolve(ctx, alice, pRef); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("bad parent %+v = %v", parent, err)
		}
	}
	// Neither AuthorizeFunc nor Permissions configured -> ErrDenied; closed UOW -> uow.ErrClosed.
	rb, _ := scope.NewRegistryBuilder(idFn)
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
	_ = prov.RegisterWithBuilder(rb)
	reg, _ := rb.Build()
	prov.SetRegistry(reg)
	pCtx, err := reg.Bind(ctx, pRef)
	if err != nil {
		t.Fatal(err)
	}
	pb, _ := scope.Current(pCtx)
	if err := prov.Authorize(pCtx, pb, "artifact.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil authz Authorize = %v", err)
	}
	var closedCtx context.Context
	_ = mgr.Within(pCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		return nil
	})
	if err := prov.Authorize(closedCtx, pb, "artifact.read"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("closed UOW Authorize = %v", err)
	}
	// Anon LoadNodeFunc branch skips membership query & missing node returns ErrDenied.
	var emptySnap hierarchy.NodeSnapshot
	_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, err := prov.ResolveAnonymous(uCtx, pRef)
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("anon private in UOW = %v", err)
		}
		_, err = prov.ResolveAnonymous(uCtx, scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "no-such"})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("anon missing in UOW = %v", err)
		}
		return nil
	})
	_ = emptySnap
	// Verify closed DB error on LoadNodeFunc membership query (ErrAuthorityUnavailable).
	badVisProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: idFn,
		LoadNode: func(c context.Context, q hierarchy.Queryer, r scope.ScopeRef, p scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			ns, e := ds.LoadNodeFunc()(c, q, r, p)
			ns.Visibility = "bogus"
			ns.Parents = []scope.ParentLink{{Ref: tRef, EdgeMode: scope.GovernanceOnly}}
			return ns, e
		},
	})
	if _, err := badVisProv.Resolve(ctx, alice, pRef); err != nil {
		t.Fatalf("bogus visibility should default to private for owner: %v", err)
	}
	// Authorize with LoadNode returning wildcard "*" deny.
	wildProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind: "harbor.project", AuthorityDB: db, Dialect: dbport.SQLiteDialect, Identity: idFn,
		LoadNode: func(c context.Context, q hierarchy.Queryer, r scope.ScopeRef, p scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			ns, e := ds.LoadNodeFunc()(c, q, r, p)
			ns.Denied = []string{"*"}
			return ns, e
		},
		AuthorizeFunc: func(context.Context, hierarchy.Snapshot, string) error { return nil },
	})
	wb, err := wildProv.Resolve(ctx, alice, pRef)
	if err != nil {
		t.Fatal(err)
	}
	wRB, _ := scope.NewRegistryBuilder(idFn)
	_ = wRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
	_ = wildProv.RegisterWithBuilder(wRB)
	wReg, _ := wRB.Build()
	wCtx, _ := wReg.Bind(ctx, pRef)
	if err := wildProv.Authorize(wCtx, wb, "anything"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("wildcard deny = %v", err)
	}
}
