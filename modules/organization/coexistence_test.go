package organization_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/organization"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubHierarchyAuth struct {
	parents []scope.ParentLink
	err     error
}

func (a stubHierarchyAuth) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "rev-1"}, nil
}
func (a stubHierarchyAuth) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (a stubHierarchyAuth) Parents(context.Context, scope.ScopeBinding) ([]scope.ParentLink, error) {
	return a.parents, a.err
}

type customChildProv struct{}

func (customChildProv) Kinds() []string { return []string{"harbor.project"} }
func (customChildProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "p1"}, nil
}
func (customChildProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestRegisterWithBuilderAndCoexistence(t *testing.T) {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		t.Fatalf("NewRegistryBuilder: %v", err)
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		t.Fatalf("Register tenant: %v", err)
	}
	entRef := scope.ScopeRef{TenantID: "t-1", Kind: contracts.EnterpriseKind, ID: "11111111-1111-4111-8111-111111111111"}
	orgRef := scope.ScopeRef{TenantID: "t-1", Kind: contracts.OrganizationKind, ID: "22222222-2222-4222-8222-222222222222"}
	orgProv, err := organization.RegisterWithBuilder(rb, stubHierarchyAuth{
		parents: []scope.ParentLink{{Ref: entRef, EdgeMode: scope.GovernanceOnly}},
	})
	if err != nil {
		t.Fatalf("RegisterWithBuilder: %v", err)
	}
	if err := rb.RegisterKind(scope.KindRegistration{
		Kind:     "harbor.project",
		Provider: customChildProv{},
		Parents: []scope.ParentEdge{
			{ParentKind: contracts.OrganizationKind, Mode: scope.InheritPermissions, Optional: true},
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
	}); err != nil {
		t.Fatalf("Register harbor.project: %v", err)
	}
	reg, err := rb.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !reg.IsRegisteredKind(contracts.OrganizationKind) || !reg.IsRegisteredKind("harbor.project") {
		t.Fatal("expected both org.organization and harbor.project registered")
	}

	// Verify Provider.Parents for enterprise, org, and invalid IDs.
	entLinks, err := orgProv.Parents(context.Background(), scope.ScopeBinding{Ref: entRef})
	if err != nil || len(entLinks) != 1 || entLinks[0].Ref.Kind != "tenant" {
		t.Fatalf("enterprise Parents = (%v, %v)", entLinks, err)
	}
	orgLinks, err := orgProv.Parents(context.Background(), scope.ScopeBinding{Ref: orgRef})
	if err != nil || len(orgLinks) != 1 || orgLinks[0].Ref != entRef {
		t.Fatalf("org Parents = (%v, %v)", orgLinks, err)
	}
	if _, err := orgProv.Parents(context.Background(), scope.ScopeBinding{Ref: scope.ScopeRef{TenantID: "t-1", Kind: contracts.OrganizationKind, ID: "not-a-uuid"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("invalid org ID Parents = %v, want ErrDenied", err)
	}
	if _, err := organization.RegisterWithBuilder(nil, stubHierarchyAuth{}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("nil builder = %v, want ErrInvalid", err)
	}
	// nil authority rejected; nil receiver / nil ctx / invalid kind / fallback authority without Parents().
	if _, err := organization.RegisterWithBuilder(rb, nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("nil authority = %v, want ErrInvalid", err)
	}
	if _, err := organization.RegisterWithBuilder(rb, stubHierarchyAuth{}); err == nil {
		t.Fatal("expected duplicate kind registration error")
	}
	var nilProv *organization.Provider
	if _, err := nilProv.Parents(context.Background(), scope.ScopeBinding{Ref: entRef}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := orgProv.Parents(nil, scope.ScopeBinding{Ref: entRef}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := orgProv.Parents(context.Background(), scope.ScopeBinding{Ref: scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	fbProv, err := organization.NewProvider(fallbackOnlyAuth{})
	if err != nil {
		t.Fatal(err)
	}
	fbLinks, err := fbProv.Parents(context.Background(), scope.ScopeBinding{Ref: orgRef})
	if err != nil || len(fbLinks) != 1 || fbLinks[0].Ref.Kind != "tenant" || fbLinks[0].EdgeMode != scope.GovernanceOnly {
		t.Fatalf("fallback Parents = (%v, %v)", fbLinks, err)
	}
}

type fallbackOnlyAuth struct{}

func (fallbackOnlyAuth) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "r1"}, nil
}
func (fallbackOnlyAuth) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
