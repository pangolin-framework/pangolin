package tenancy

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubTenantAuthority struct {
	rev string
	err error
}

func (s stubTenantAuthority) Check(_ context.Context, _ scope.PrincipalRef, _ string) (string, error) {
	return s.rev, s.err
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
}
