package organization

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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

	// Nil receiver / nil authority / nil ctx fail closed.
	var nilProv *Provider
	if _, err := nilProv.CheckMembership(ctx, alice, orgRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil Provider CheckMembership = %v, want ErrDenied", err)
	}
	if _, err := (&Provider{}).CheckMembership(ctx, alice, orgRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil authority Provider CheckMembership = %v, want ErrDenied", err)
	}
	var nilStore *Store
	if _, err := nilStore.CheckMembership(ctx, alice, orgRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil Store CheckMembership = %v, want ErrDenied", err)
	}

	// Authority without scope.MembershipChecker fails closed with ErrAuthorityUnavailable.
	pPlain, err := NewProvider(authority{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pPlain.CheckMembership(nil, alice, orgRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil ctx CheckMembership = %v, want ErrDenied", err)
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
	// Invalid principal kind or blank ID fails closed with ErrDenied.
	if _, err := pCap.CheckMembership(ctx, scope.PrincipalRef{Kind: "bad", ID: "alice"}, orgRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("bad principal kind CheckMembership = %v, want ErrDenied", err)
	}
	if _, err := pCap.CheckMembership(ctx, scope.PrincipalRef{Kind: "user", ID: ""}, orgRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("empty principal ID CheckMembership = %v, want ErrDenied", err)
	}
	if rev, err := pCap.CheckMembership(ctx, alice, orgRef); err != nil || rev != "org-rev-42" {
		t.Fatalf("capable CheckMembership = (%q, %v)", rev, err)
	}
}

func TestStoreCheckMembershipInActiveUOWAndNonMemberDenied(t *testing.T) {
	ctx := context.Background()
	f := newSQLiteOrgFixture(t, "t1")
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	worker := scope.PrincipalRef{Kind: "service", ID: "worker-1"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	f.seedTenantMember(worker)

	aliceCtx := f.tenantCtx(alice)
	org, err := f.store.CreateOrganization(aliceCtx, contracts.CreateOrganization{
		TenantID:       "t1",
		Slug:           "acme-uow",
		IdempotencyKey: "org-uow-check-1",
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	// Active ReadWrite UOW bound as worker checks alice's org membership via uowAuthTx (same transaction).
	workerCtx := f.tenantCtx(worker)
	var staleTxCtx context.Context
	if err := f.mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		staleTxCtx = txCtx
		rev, err := f.store.CheckMembership(txCtx, alice, org.Ref)
		if err != nil || rev == "" {
			t.Fatalf("CheckMembership(alice) in UOW = (%q, %v)", rev, err)
		}
		if _, err := f.store.CheckMembership(txCtx, bob, org.Ref); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("CheckMembership(non-member bob) in UOW = %v, want ErrDenied", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("Within ReadWrite: %v", err)
	}

	// Closed UOW context fails closed with ErrAuthorityUnavailable.
	if _, err := f.store.CheckMembership(staleTxCtx, alice, org.Ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("CheckMembership with closed UOW ctx = %v, want ErrAuthorityUnavailable", err)
	}
	// Standalone outside UOW still succeeds via BeginReadTx (unauthenticated Verify path).
	if rev, err := f.store.CheckMembership(ctx, alice, org.Ref); err != nil || rev == "" {
		t.Fatalf("CheckMembership outside UOW = (%q, %v)", rev, err)
	}

	// P1 #1: Cross-tenant bound scope or cross-tenant ambient identity MUST fail closed with ErrDenied
	// even when calling Store.CheckMembership directly (bypassing scope.Registry).
	t2Res := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return worker, "t2", true
	})
	t2BoundCtx, err := t2Res.Bind(ctx, scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CheckMembership(t2BoundCtx, alice, org.Ref); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant bound CheckMembership = %v, want ErrDenied", err)
	}
	// Cross-tenant ambient identity (even without scope.Current) also fails closed with ErrDenied.
	fCross := *f.store
	fCross.options.Identity = func(context.Context) (scope.PrincipalRef, string, bool) {
		return worker, "t2", true
	}
	if _, err := fCross.CheckMembership(ctx, alice, org.Ref); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant identity CheckMembership = %v, want ErrDenied", err)
	}
}
