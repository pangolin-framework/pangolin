package tenancy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	secidentity "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type impVerifier struct {
	principal scope.PrincipalRef
	tenant    string
}

func (v impVerifier) Kind() string { return secidentity.BearerKind }
func (v impVerifier) Verify(context.Context, secidentity.Credential) (secidentity.Result, error) {
	return secidentity.Result{
		Status:    secidentity.StatusAuthenticated,
		Principal: v.principal,
		Tenant:    v.tenant,
		Method:    secidentity.MethodJWT,
	}, nil
}

func TestImpersonateClearsTenancyIdentityAndScope(t *testing.T) {
	pipe, err := secidentity.NewPipeline(impVerifier{
		principal: scope.PrincipalRef{Kind: "user", ID: "admin"},
		tenant:    "t1",
	})
	if err != nil {
		t.Fatal(err)
	}
	authCtx, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	auth := authorityFunc(func(context.Context, scope.PrincipalRef, string) (string, error) { return "1", nil })
	tr, err := NewResolver(secidentity.Identity, auth)
	if err != nil {
		t.Fatal(err)
	}
	tenantCtx, err := tr.Resolve(authCtx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	sr, err := scope.NewRegistry(Identity, Provider{Authority: auth, Permission: func(context.Context, scope.ScopeBinding, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	boundCtx, err := sr.Bind(tenantCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	imp := &secidentity.Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}
	impCtx, err := imp.Impersonate(boundCtx, secidentity.ImpersonationRequest{
		Target: scope.PrincipalRef{Kind: "user", ID: "bob"},
		Tenant: "t1",
		Reason: "ticket-1",
	})
	if err != nil {
		t.Fatalf("Impersonate: %v", err)
	}
	if _, _, ok := Identity(impCtx); ok {
		t.Fatal("stale tenancy.Identity survived impersonation")
	}
	if _, ok := scope.Current(impCtx); ok {
		t.Fatal("stale scope.Current survived impersonation")
	}
}

func TestProviderAuthorizeFailsClosedOnEndedUOW(t *testing.T) {
	auth := authorityFunc(func(context.Context, scope.PrincipalRef, string) (string, error) { return "1", nil })
	tr, _ := NewResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, auth)
	tenantCtx, err := tr.Resolve(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	p := Provider{Authority: auth, Permission: func(context.Context, scope.ScopeBinding, string) error { return nil }}
	sr, _ := scope.NewRegistry(Identity, p)
	bound, err := sr.Bind(tenantCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	m, _ := uow.NewManager(providerResource{}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 1,
	})
	var endedCtx context.Context
	var admittedBinding scope.ScopeBinding
	if err := m.Within(bound, uow.Options{}, func(uctx context.Context) error {
		endedCtx = uctx
		admittedBinding, _ = scope.Current(uctx)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Using the ended UOW context MUST fail closed with uow.ErrClosed, NOT re-resolve and allow!
	if err := p.Authorize(endedCtx, admittedBinding, "books.read"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("Provider.Authorize on ended UOW: got %v want uow.ErrClosed", err)
	}
}
