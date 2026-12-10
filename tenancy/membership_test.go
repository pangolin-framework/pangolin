package tenancy

import (
	"context"
	"errors"
	"testing"

	secidentity "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubTenantAuthority struct {
	rev string
	err error
}

func (s stubTenantAuthority) Check(_ context.Context, _ scope.PrincipalRef, _ string) (string, error) {
	return s.rev, s.err
}

type stubSecVerifier struct {
	res secidentity.Result
}

func (v stubSecVerifier) Kind() string { return secidentity.ServiceKind }
func (v stubSecVerifier) Verify(context.Context, secidentity.Credential) (secidentity.Result, error) {
	return v.res, nil
}

func TestProviderCheckMembership(t *testing.T) {
	ctx := context.Background()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	// Succeeds without requiring ambient Identity(ctx) to match alice.
	p := Provider{Authority: stubTenantAuthority{rev: "rev-1"}}
	if rev, err := p.CheckMembership(ctx, alice, t1); err != nil || rev != "rev-1" {
		t.Fatalf("CheckMembership = (%q, %v), want (rev-1, nil)", rev, err)
	}
	// Empty revision fails closed with ErrAuthorityUnavailable.
	pEmpty := Provider{Authority: stubTenantAuthority{rev: ""}}
	if _, err := pEmpty.CheckMembership(ctx, alice, t1); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("empty rev err = %v, want ErrAuthorityUnavailable", err)
	}
	// Authority error propagates.
	pDenied := Provider{Authority: stubTenantAuthority{err: scope.ErrDenied}}
	if _, err := pDenied.CheckMembership(ctx, alice, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied err = %v, want ErrDenied", err)
	}
	// Invalid inputs / nil authority fail closed.
	if _, err := (Provider{}).CheckMembership(ctx, alice, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil authority err = %v, want ErrDenied", err)
	}
	if _, err := p.CheckMembership(nil, alice, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil ctx err = %v, want ErrDenied", err)
	}
	if _, err := p.CheckMembership(ctx, scope.PrincipalRef{Kind: "bad", ID: "x"}, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("bad principal err = %v, want ErrDenied", err)
	}
	if _, err := p.CheckMembership(ctx, alice, scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "o1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("non-tenant kind err = %v, want ErrDenied", err)
	}

	// P1 #1: Direct Provider.CheckMembership MUST block cross-tenant probing when ctx carries
	// a bound scope, tenancy.Identity, or security/identity.Identity for a different tenant,
	// while still allowing an unauthenticated ctx (Verify path) or same-tenant ctx.
	t2Bound, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "worker-2"}, "t2", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CheckMembership(t2Bound, alice, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant bound scope CheckMembership = %v, want ErrDenied", err)
	}
	t2Res, err := NewResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "worker-2"}, "t2", true
	}, stubTenantAuthority{rev: "rev-2"})
	if err != nil {
		t.Fatal(err)
	}
	t2TenancyCtx, err := t2Res.Resolve(ctx, "t2", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CheckMembership(t2TenancyCtx, alice, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant tenancy.Identity CheckMembership = %v, want ErrDenied", err)
	}
	authAs := func(principalID, tenantID string) context.Context {
		pipe, err := secidentity.NewPipeline(stubSecVerifier{res: secidentity.Result{
			Status:    secidentity.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: secidentity.PrincipalService, ID: principalID},
			Tenant:    tenantID,
			Method:    secidentity.MethodService,
		}})
		if err != nil {
			t.Fatal(err)
		}
		authed, err := pipe.AuthenticateCredential(ctx, secidentity.Credential{Kind: secidentity.ServiceKind, Value: "svc-token"})
		if err != nil {
			t.Fatal(err)
		}
		return authed
	}
	t2SecIDCtx := authAs("worker-2", "t2")
	if _, err := p.CheckMembership(t2SecIDCtx, alice, t1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant secidentity.Identity CheckMembership = %v, want ErrDenied", err)
	}
	// Same-tenant context succeeds.
	t1SecIDCtx := authAs("worker-1", "t1")
	if rev, err := p.CheckMembership(t1SecIDCtx, alice, t1); err != nil || rev != "rev-1" {
		t.Fatalf("same-tenant secidentity CheckMembership = (%q, %v)", rev, err)
	}
}
