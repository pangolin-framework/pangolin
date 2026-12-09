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

	// TenantScopeProvider.CheckMembership succeeds for valid tenant & principal.
	if rev, err := reg.CheckMembership(ctx, alice, t1); err != nil || rev != "tenant-v1" {
		t.Fatalf("CheckMembership(tenant) = (%q, %v)", rev, err)
	}
	// Org provider implementing MembershipChecker succeeds.
	if rev, err := reg.CheckMembership(ctx, alice, org1); err != nil || rev != "org-rev-1" {
		t.Fatalf("CheckMembership(org) = (%q, %v)", rev, err)
	}
	// Empty revision fails closed with ErrAuthorityUnavailable.
	orgProv.rev = ""
	if _, err := reg.CheckMembership(ctx, alice, org1); !errors.Is(err, ErrAuthorityUnavailable) {
		t.Fatalf("empty rev err = %v, want ErrAuthorityUnavailable", err)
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
	// TenantScopeProvider direct edge cases.
	if _, err := (TenantScopeProvider{}).CheckMembership(ctx, alice, t1); !errors.Is(err, ErrDenied) {
		t.Fatalf("nil Identity err = %v, want ErrDenied", err)
	}
	if _, err := tenantProv.CheckMembership(ctx, PrincipalRef{Kind: "user", ID: " "}, t1); !errors.Is(err, ErrDenied) {
		t.Fatalf("blank principal err = %v, want ErrDenied", err)
	}
}
