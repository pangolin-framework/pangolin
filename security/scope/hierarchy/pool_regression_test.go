package hierarchy_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type poolTestVerifier struct{}

func (poolTestVerifier) Kind() string { return "test" }
func (poolTestVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: "user", ID: "alice"},
		Tenant:    "t1",
		Method:    "test",
	}, nil
}

func openPoolRegressionDB(t *testing.T, name string, maxOpen int) *sqlite.Resource {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), name),
		MaxOpen: maxOpen,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"tenancy": tenancydb.MigrationsFor(database.EngineSQLite),
		"scope":   migration.ScopeMigrationsFor(database.EngineSQLite),
	}), 3000001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(t.Context(), []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", Directory: "scope", DependsOn: []string{"tenancy"}},
	}); err != nil {
		t.Fatal(err)
	}
	return res
}

func authAliceCtx(t *testing.T) context.Context {
	t.Helper()
	pipeline, err := identity.NewPipeline(poolTestVerifier{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := pipeline.AuthenticateCredential(t.Context(), identity.Credential{Kind: "test", Value: "x"})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestConcurrentBindExhaustsPool(t *testing.T) {
	const conns = 4
	res := openPoolRegressionDB(t, "repro.db", conns)
	db, dialect := res.Pool(), res.Dialect()
	if _, err := db.Exec("INSERT INTO pangolin_resource_scopes (tenant_id, scope_kind, scope_id, state, version) VALUES ('t1', 'project', 'p1', 'active', 1)"); err != nil {
		t.Fatal(err)
	}

	var inside sync.WaitGroup
	inside.Add(conns)
	tickets := make(chan struct{}, conns)
	host, err := tenancy.NewStaticHostAuthority("t1", "1")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "project",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		AuthorityDB: db,
		Dialect:     dialect,
		Identity:    identity.Identity,
		Tenants:     host,
		LoadNode: func(_ context.Context, _ hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			select {
			case tickets <- struct{}{}:
				inside.Done()
				inside.Wait()
			default:
			}
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	builder, err := scope.NewRegistryBuilder(identity.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: identity.Identity}}); err != nil {
		t.Fatal(err)
	}
	if err := provider.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	registry, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	provider.SetRegistry(registry)

	ctx, cancel := context.WithTimeout(authAliceCtx(t), 5*time.Second)
	defer cancel()
	var callers sync.WaitGroup
	for range conns {
		callers.Go(func() {
			if _, err := registry.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "project", ID: "p1"}); err != nil {
				t.Errorf("Bind: %v", err)
			}
		})
	}
	callers.Wait()
}

func TestSingleConnectionMultiHopAdmitAndTenantDB(t *testing.T) {
	res := openPoolRegressionDB(t, "single.db", 1)
	db, dialect := res.Pool(), res.Dialect()
	if _, err := db.Exec(`INSERT INTO pangolin_resource_scopes (tenant_id, scope_kind, scope_id, state, version) VALUES ('t1', 'group', 'g1', 'active', 1), ('t1', 'project', 'p1', 'active', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO pangolin_security_tenant_memberships (tenant_id, principal_kind, principal_id, state, revision) VALUES ('t1', 'user', 'alice', 'active', 1)`); err != nil {
		t.Fatal(err)
	}
	tenantAuth := tenancydb.Authority{DB: db, Dialect: dialect}
	groupProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "group",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		AuthorityDB: db,
		Dialect:     dialect,
		Identity:    identity.Identity,
		Tenants:     tenantAuth,
		LoadNode: func(_ context.Context, _ hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	projProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "project",
		Parents:     []scope.ParentEdge{{ParentKind: "group", Mode: scope.InheritPermissions}},
		AuthorityDB: db,
		Dialect:     dialect,
		Identity:    identity.Identity,
		Tenants:     tenantAuth,
		LoadNode: func(_ context.Context, _ hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "group", ID: "g1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	builder, err := scope.NewRegistryBuilder(identity.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: identity.Identity}}); err != nil {
		t.Fatal(err)
	}
	if err := groupProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	if err := projProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	registry, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	groupProv.SetRegistry(registry)
	projProv.SetRegistry(registry)

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(authAliceCtx(t), 5*time.Second)
	defer cancel()
	boundCtx, err := registry.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "project", ID: "p1"})
	if err != nil {
		t.Fatalf("Bind on MaxOpen=1 failed: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(context.Context) error {
				return nil
			}); err != nil {
				t.Errorf("Within on MaxOpen=1 failed: %v", err)
			}
		})
	}
	wg.Wait()
}

func TestSnapshotConsistencyAcrossAncestors(t *testing.T) {
	res := openPoolRegressionDB(t, "snapshot.db", 2)
	db, dialect := res.Pool(), res.Dialect()
	if _, err := db.Exec(`INSERT INTO pangolin_resource_scopes (tenant_id, scope_kind, scope_id, state, version) VALUES ('t1', 'group', 'g1', 'active', 1), ('t1', 'project', 'p1', 'active', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO pangolin_security_tenant_memberships (tenant_id, principal_kind, principal_id, state, revision) VALUES ('t1', 'user', 'alice', 'active', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE test_project_state (scope_id TEXT PRIMARY KEY, parent_id TEXT NOT NULL, version INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO test_project_state (scope_id, parent_id, version) VALUES ('p1', 'g1', 1)`); err != nil {
		t.Fatal(err)
	}

	inTx := make(chan struct{})
	updated := make(chan struct{})
	var firstLoad atomic.Bool
	tenantAuth := tenancydb.Authority{DB: db, Dialect: dialect}
	groupProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "group",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		AuthorityDB: db,
		Dialect:     dialect,
		Identity:    identity.Identity,
		Tenants:     tenantAuth,
		LoadNode: func(_ context.Context, _ hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	projProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "project",
		Parents:     []scope.ParentEdge{{ParentKind: "group", Mode: scope.InheritPermissions}},
		AuthorityDB: db,
		Dialect:     dialect,
		Identity:    identity.Identity,
		Tenants:     tenantAuth,
		LoadNode: func(ctx context.Context, q hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			var parentID string
			var ver int64
			if err := q.QueryRow(ctx, `SELECT parent_id, version FROM test_project_state WHERE scope_id = ?`, ref.ID).Scan(&parentID, &ver); err != nil {
				return hierarchy.NodeSnapshot{}, err
			}
			if firstLoad.CompareAndSwap(false, true) {
				close(inTx)
				<-updated
			}
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       ver,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "group", ID: parentID}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	builder, err := scope.NewRegistryBuilder(identity.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: identity.Identity}}); err != nil {
		t.Fatal(err)
	}
	if err := groupProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	if err := projProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	registry, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	groupProv.SetRegistry(registry)
	projProv.SetRegistry(registry)

	go func() {
		<-inTx
		// Suspend g1 and bump project version in a separate connection while Bind holds its snapshot.
		_, _ = db.Exec(`UPDATE pangolin_resource_scopes SET state = 'suspended', version = 2 WHERE tenant_id = 't1' AND scope_kind = 'group' AND scope_id = 'g1'`)
		_, _ = db.Exec(`UPDATE test_project_state SET version = 2 WHERE scope_id = 'p1'`)
		close(updated)
	}()

	ctx, cancel := context.WithTimeout(authAliceCtx(t), 5*time.Second)
	defer cancel()
	boundCtx, err := registry.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "project", ID: "p1"})
	if err != nil {
		t.Fatalf("expected Bind to observe consistent pre-commit snapshot, got %v", err)
	}
	b, ok := scope.Current(boundCtx)
	if !ok || b.Ref.ID != "p1" {
		t.Fatalf("unexpected binding: (%+v, %v)", b, ok)
	}
	// A subsequent Bind after commit observes the suspended ancestor and fails closed.
	if _, err := registry.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "project", ID: "p1"}); err == nil {
		t.Fatal("expected subsequent Bind to reject suspended ancestor")
	}
}

func TestSeparateAuthorityDBsDoNotCrossReuse(t *testing.T) {
	resA := openPoolRegressionDB(t, "a.db", 1)
	resB := openPoolRegressionDB(t, "b.db", 1)
	dbA, dialectA := resA.Pool(), resA.Dialect()
	dbB, dialectB := resB.Pool(), resB.Dialect()
	if _, err := dbA.Exec(`INSERT INTO pangolin_resource_scopes (tenant_id, scope_kind, scope_id, state, version) VALUES ('t1', 'project', 'p1', 'active', 1), ('t1', 'group', 'g1', 'active', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := dbB.Exec(`CREATE TABLE test_group_only (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := dbB.Exec(`INSERT INTO test_group_only (id) VALUES ('g1')`); err != nil {
		t.Fatal(err)
	}
	host, err := tenancy.NewStaticHostAuthority("t1", "1")
	if err != nil {
		t.Fatal(err)
	}
	groupProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "group",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		AuthorityDB: dbB,
		Dialect:     dialectB,
		Identity:    identity.Identity,
		Tenants:     host,
		LoadNode: func(ctx context.Context, q hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			// Succeeds only if queried against dbB, never dbA.
			var id string
			if err := q.QueryRow(ctx, `SELECT id FROM test_group_only WHERE id = ?`, ref.ID).Scan(&id); err != nil {
				return hierarchy.NodeSnapshot{}, err
			}
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	projProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "project",
		Parents:     []scope.ParentEdge{{ParentKind: "group", Mode: scope.InheritPermissions}},
		AuthorityDB: dbA,
		Dialect:     dialectA,
		Identity:    identity.Identity,
		Tenants:     host,
		LoadNode: func(_ context.Context, _ hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "group", ID: "g1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	builder, err := scope.NewRegistryBuilder(identity.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: identity.Identity}}); err != nil {
		t.Fatal(err)
	}
	if err := groupProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	if err := projProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	registry, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	groupProv.SetRegistry(registry)
	projProv.SetRegistry(registry)

	ctx, cancel := context.WithTimeout(authAliceCtx(t), 5*time.Second)
	defer cancel()
	if _, err := registry.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "project", ID: "p1"}); err != nil {
		t.Fatalf("Bind with separate AuthorityDBs failed: %v", err)
	}
}
