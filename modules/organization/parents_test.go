package organization

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

func TestStoreParentsAndClosedUOW(t *testing.T) {
	f := newSQLiteOrgFixture(t, "t-par")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	f.seedTenantMember(alice)
	ctx := f.tenantCtx(alice)

	var nilStore *Store
	if _, err := nilStore.Parents(ctx, scope.ScopeBinding{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := f.store.Parents(nil, scope.ScopeBinding{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := f.store.Parents(ctx, scope.ScopeBinding{Ref: scope.ScopeRef{TenantID: f.tenant, Kind: "tenant", ID: f.tenant}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := f.store.Parents(ctx, scope.ScopeBinding{Ref: scope.ScopeRef{TenantID: f.tenant, Kind: contracts.OrganizationKind, ID: "not-a-uuid"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	ent, err := f.store.CreateEnterprise(ctx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-p", IdempotencyKey: "ep1"})
	if err != nil {
		t.Fatal(err)
	}
	entID := ent.Ref.ID
	childOrg, err := f.store.CreateOrganization(ctx, contracts.CreateOrganization{TenantID: f.tenant, EnterpriseID: &entID, Slug: "org-child", IdempotencyKey: "oc1"})
	if err != nil {
		t.Fatal(err)
	}
	soloOrg, err := f.store.CreateOrganization(ctx, contracts.CreateOrganization{TenantID: f.tenant, Slug: "org-solo", IdempotencyKey: "os1"})
	if err != nil {
		t.Fatal(err)
	}
	missingOrg := scope.ScopeRef{TenantID: f.tenant, Kind: contracts.OrganizationKind, ID: "33333333-3333-4333-8333-333333333333"}

	// Enterprise -> tenant (GovernanceOnly).
	links, err := f.store.Parents(ctx, scope.ScopeBinding{Ref: ent.Ref})
	if err != nil || len(links) != 1 || links[0].Ref.Kind != "tenant" || links[0].EdgeMode != scope.GovernanceOnly {
		t.Fatalf("ent Parents = (%v, %v)", links, err)
	}
	// Outside UOW: child -> enterprise, solo -> tenant, missing -> ErrNotFound.
	links, err = f.store.Parents(ctx, scope.ScopeBinding{Ref: childOrg.Ref})
	if err != nil || len(links) != 1 || links[0].Ref != ent.Ref {
		t.Fatalf("child Parents outside UOW = (%v, %v)", links, err)
	}
	links, err = f.store.Parents(ctx, scope.ScopeBinding{Ref: soloOrg.Ref})
	if err != nil || len(links) != 1 || links[0].Ref.Kind != "tenant" {
		t.Fatalf("solo Parents outside UOW = (%v, %v)", links, err)
	}
	if _, err := f.store.Parents(ctx, scope.ScopeBinding{Ref: missingOrg}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Parents outside UOW = %v", err)
	}

	// Inside active UOW & closed UOW.
	var closedCtx context.Context
	if err := f.mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if links, err := f.store.Parents(uCtx, scope.ScopeBinding{Ref: childOrg.Ref}); err != nil || len(links) != 1 || links[0].Ref != ent.Ref {
			t.Fatalf("child Parents in UOW = (%v, %v)", links, err)
		}
		if _, err := f.store.Parents(uCtx, scope.ScopeBinding{Ref: missingOrg}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing Parents in UOW = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Parents(closedCtx, scope.ScopeBinding{Ref: childOrg.Ref}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("closed UOW Parents = %v", err)
	}
}

func TestHierarchyProviderAndOrgStoreShareSingleConn(t *testing.T) {
	f := sqliteOrgFixtureWithReader(t, "t-share", false)
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	f.seedTenantMember(alice)
	tenantCtx := f.tenantCtx(alice)

	ent, err := f.store.CreateEnterprise(tenantCtx, contracts.CreateEnterprise{TenantID: f.tenant, Slug: "ent-share", IdempotencyKey: "es1"})
	if err != nil {
		t.Fatal(err)
	}
	entID := ent.Ref.ID
	org, err := f.store.CreateOrganization(tenantCtx, contracts.CreateOrganization{TenantID: f.tenant, EnterpriseID: &entID, Slug: "org-share", IdempotencyKey: "os1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(t.Context(),
		`INSERT INTO pangolin_resource_scopes(tenant_id, scope_kind, scope_id, state, version) VALUES (?, 'project', 'p1', 'active', 1)`,
		f.tenant,
	); err != nil {
		t.Fatal(err)
	}
	// Restrict the shared pool to 1 connection after seeding to verify Bind and
	// Within (scope.Admit) reuse the active read-only snapshot across
	// hierarchy.Provider, organization.Store.Parents, and tenancydb.Authority.
	f.db.SetMaxOpenConns(1)

	tenantAuth := tenancydb.Authority{DB: f.db, Dialect: f.res.Dialect()}
	projProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "project",
		Parents:     []scope.ParentEdge{{ParentKind: contracts.OrganizationKind, Mode: scope.GovernanceOnly}},
		AuthorityDB: f.db,
		Dialect:     f.res.Dialect(),
		Identity:    tenancy.Identity,
		Tenants:     tenantAuth,
		LoadNode: func(_ context.Context, _ hierarchy.Queryer, ref scope.ScopeRef, _ scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			return hierarchy.NodeSnapshot{
				Ref:           ref,
				State:         "active",
				Visibility:    hierarchy.VisibilityPrivate,
				Version:       1,
				MemberRole:    "owner",
				HasActiveRole: true,
				Parents:       []scope.ParentLink{{Ref: org.Ref, EdgeMode: scope.GovernanceOnly}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	builder, err := scope.NewRegistryBuilder(tenancy.Identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.RegisterKind(scope.KindRegistration{
		Kind:     "tenant",
		Provider: tenancy.Provider{Authority: tenantAuth, Permission: func(context.Context, scope.ScopeBinding, string) error { return nil }},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterWithBuilder(builder, f.store); err != nil {
		t.Fatal(err)
	}
	if err := projProv.RegisterWithBuilder(builder); err != nil {
		t.Fatal(err)
	}
	reg, err := builder.Build()
	if err != nil {
		t.Fatal(err)
	}
	projProv.SetRegistry(reg)

	ctx, cancel := context.WithTimeout(tenantCtx, 5*time.Second)
	defer cancel()
	boundCtx, err := reg.Bind(ctx, scope.ScopeRef{TenantID: f.tenant, Kind: "project", ID: "p1"})
	if err != nil {
		t.Fatalf("Bind sharing single conn with organization.Store failed: %v", err)
	}
	if err := f.mgr.Within(boundCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("Within (scope.Admit) sharing single conn with organization.Store failed: %v", err)
	}
}
