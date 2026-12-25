package organization

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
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
