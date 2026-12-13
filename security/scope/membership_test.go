package scope

import (
	"context"
	"errors"
	"testing"
)

type noMembershipProvider struct{}

func (noMembershipProvider) Kinds() []string { return []string{"custom"} }
func (noMembershipProvider) Resolve(_ context.Context, p PrincipalRef, r ScopeRef) (ScopeBinding, error) {
	return ScopeBinding{Ref: r, Principal: p, AuthorityRevision: "1"}, nil
}
func (noMembershipProvider) Authorize(context.Context, ScopeBinding, string) error { return nil }

type stubMembershipProvider struct {
	rev string
	err error
}

func (stubMembershipProvider) Kinds() []string { return []string{"org.organization"} }
func (stubMembershipProvider) Resolve(_ context.Context, p PrincipalRef, r ScopeRef) (ScopeBinding, error) {
	return ScopeBinding{Ref: r, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubMembershipProvider) Authorize(context.Context, ScopeBinding, string) error { return nil }
func (s stubMembershipProvider) CheckMembership(context.Context, PrincipalRef, ScopeRef) (string, error) {
	return s.rev, s.err
}

func TestRegistryAndTenantProviderCheckMembership(t *testing.T) {
	ctx := context.Background()
	idReader := func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "service", ID: "apikey:k1"}, "t1", true
	}
	tenantProv := TenantScopeProvider{Identity: idReader}
	orgProv := &stubMembershipProvider{rev: "org-rev-1"}
	reg, err := NewRegistry(idReader, tenantProv, orgProv, noMembershipProvider{})
	if err != nil {
		t.Fatal(err)
	}

	alice := PrincipalRef{Kind: "user", ID: "alice"}
	t1 := ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	org1 := ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"}

	// TenantScopeProvider carries no tenancy.Authority projection, so Registry.CheckMembership MUST fail closed.
	if _, err := reg.CheckMembership(ctx, alice, t1); !errors.Is(err, ErrAuthorityUnavailable) {
		t.Fatalf("CheckMembership(TenantScopeProvider) = %v, want ErrAuthorityUnavailable", err)
	}
	// Org provider implementing MembershipChecker succeeds.
	if rev, err := reg.CheckMembership(ctx, alice, org1); err != nil || rev != "org-rev-1" {
		t.Fatalf("CheckMembership(org) = (%q, %v)", rev, err)
	}
	// Empty or whitespace-only revision fails closed with ErrAuthorityUnavailable.
	orgProv.rev = "   "
	if _, err := reg.CheckMembership(ctx, alice, org1); !errors.Is(err, ErrAuthorityUnavailable) {
		t.Fatalf("blank rev err = %v, want ErrAuthorityUnavailable", err)
	}
	// Propagated error from provider.
	orgProv.err = ErrDenied
	if _, err := reg.CheckMembership(ctx, alice, org1); !errors.Is(err, ErrDenied) {
		t.Fatalf("provider err = %v, want ErrDenied", err)
	}
	// Provider lacking MembershipChecker fails closed with ErrAuthorityUnavailable.
	if _, err := reg.CheckMembership(ctx, alice, ScopeRef{TenantID: "t1", Kind: "custom", ID: "c1"}); !errors.Is(err, ErrAuthorityUnavailable) {
		t.Fatalf("no MembershipChecker err = %v, want ErrAuthorityUnavailable", err)
	}
	// Unsupported kind fails closed with ErrKindUnsupported.
	if _, err := reg.CheckMembership(ctx, alice, ScopeRef{TenantID: "t1", Kind: "missing", ID: "m1"}); !errors.Is(err, ErrKindUnsupported) {
		t.Fatalf("unsupported kind err = %v, want ErrKindUnsupported", err)
	}
	// Invalid inputs fail closed.
	var nilReg *Registry
	if _, err := nilReg.CheckMembership(ctx, alice, t1); !errors.Is(err, ErrDenied) {
		t.Fatalf("nil registry err = %v, want ErrDenied", err)
	}
	if _, err := reg.CheckMembership(nil, alice, t1); !errors.Is(err, ErrDenied) {
		t.Fatalf("nil ctx err = %v, want ErrDenied", err)
	}
	if _, err := reg.CheckMembership(ctx, alice, ScopeRef{TenantID: "t1", Kind: "tenant", ID: "wrong"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid ref err = %v, want ErrInvalid", err)
	}
	if _, err := reg.CheckMembership(ctx, PrincipalRef{Kind: "bad", ID: "x"}, t1); !errors.Is(err, ErrDenied) {
		t.Fatalf("bad principal kind err = %v, want ErrDenied", err)
	}

	// P1 #1: Cross-tenant probing MUST fail closed when ctx carries an authenticated
	// identity or bound scope for a different tenant, while an unauthenticated ctx
	// (such as apikey.Service.Verify before identity binding) is permitted.
	orgProv.err = nil
	orgProv.rev = "org-rev-2"
	type idKey struct{}
	ctxIdentity := func(c context.Context) (PrincipalRef, string, bool) {
		v, ok := c.Value(idKey{}).(struct {
			p PrincipalRef
			t string
		})
		return v.p, v.t, ok
	}
	regDyn, err := NewRegistry(ctxIdentity, TenantScopeProvider{Identity: ctxIdentity}, orgProv)
	if err != nil {
		t.Fatal(err)
	}
	// Unauthenticated ctx (Verify path) succeeds.
	if rev, err := regDyn.CheckMembership(ctx, alice, org1); err != nil || rev != "org-rev-2" {
		t.Fatalf("unauthenticated CheckMembership = (%q, %v), want org-rev-2", rev, err)
	}
	// Same-tenant identity succeeds.
	t1IdentityCtx := context.WithValue(ctx, idKey{}, struct {
		p PrincipalRef
		t string
	}{p: PrincipalRef{Kind: "service", ID: "worker-1"}, t: "t1"})
	if rev, err := regDyn.CheckMembership(t1IdentityCtx, alice, org1); err != nil || rev != "org-rev-2" {
		t.Fatalf("same-tenant identity CheckMembership = (%q, %v)", rev, err)
	}
	// Different-tenant identity fails closed with ErrDenied.
	t2IdentityCtx := context.WithValue(ctx, idKey{}, struct {
		p PrincipalRef
		t string
	}{p: PrincipalRef{Kind: "service", ID: "worker-2"}, t: "t2"})
	if _, err := regDyn.CheckMembership(t2IdentityCtx, alice, org1); !errors.Is(err, ErrDenied) {
		t.Fatalf("cross-tenant identity CheckMembership = %v, want ErrDenied", err)
	}
	// Different-tenant bound scope fails closed even if identity reader returns false.
	t2BoundCtx, err := regDyn.Bind(t2IdentityCtx, ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})
	if err != nil {
		t.Fatal(err)
	}
	regNoID, err := NewRegistry(func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{}, "", false
	}, orgProv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := regNoID.CheckMembership(t2BoundCtx, alice, org1); !errors.Is(err, ErrDenied) {
		t.Fatalf("cross-tenant bound scope CheckMembership = %v, want ErrDenied", err)
	}
}
