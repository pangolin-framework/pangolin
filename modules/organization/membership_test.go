package organization

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type membershipCapableAuthority struct {
	authority
	rev string
	err error
}

func (m membershipCapableAuthority) CheckMembership(context.Context, scope.PrincipalRef, scope.ScopeRef) (string, error) {
	return m.rev, m.err
}

func TestProviderCheckMembershipBoundaries(t *testing.T) {
	ctx := context.Background()
	orgID := "11111111-2222-4333-8444-555555555555"
	orgRef := scope.ScopeRef{TenantID: "t1", Kind: contracts.OrganizationKind, ID: orgID}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// Authority without scope.MembershipChecker fails closed with ErrAuthorityUnavailable.
	pPlain, err := NewProvider(authority{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pPlain.CheckMembership(ctx, alice, orgRef); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("plain authority CheckMembership = %v, want ErrAuthorityUnavailable", err)
	}
	// Invalid kind or invalid UUID fails closed with ErrDenied.
	if _, err := pPlain.CheckMembership(ctx, alice, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tenant ref CheckMembership = %v, want ErrDenied", err)
	}
	if _, err := pPlain.CheckMembership(ctx, alice, scope.ScopeRef{TenantID: "t1", Kind: contracts.OrganizationKind, ID: "not-a-uuid"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("bad uuid CheckMembership = %v, want ErrDenied", err)
	}

	// Capable authority delegates cleanly.
	pCap, err := NewProvider(membershipCapableAuthority{rev: "org-rev-42"})
	if err != nil {
		t.Fatal(err)
	}
	if rev, err := pCap.CheckMembership(ctx, alice, orgRef); err != nil || rev != "org-rev-42" {
		t.Fatalf("capable CheckMembership = (%q, %v)", rev, err)
	}
}
