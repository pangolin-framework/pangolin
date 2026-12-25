package identity

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type idAncStub struct {
	ancs map[scope.ScopeRef][]scope.AncestorNode
}

func (a idAncStub) Ancestors(_ context.Context, b scope.ScopeBinding) ([]scope.AncestorNode, error) {
	return a.ancs[b.Ref], nil
}
func (idAncStub) ParallelConflict(string) scope.ParallelConflictMode { return scope.ParallelDenyWins }

func TestKeyScopeConstraintAndAnonymous(t *testing.T) {
	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	proj1 := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-1"}
	proj2 := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-2"}
	otherTenant := scope.ScopeRef{TenantID: "t2", Kind: "harbor.project", ID: "proj-1"}

	anc := idAncStub{ancs: map[scope.ScopeRef][]scope.AncestorNode{
		proj1: {{Ref: orgA, PositiveReachable: true}},
	}}

	// Exact blocks child.
	if ok, err := CheckKeyScope(context.Background(), proj1, KeyScopeConstraint{BoundScope: orgA, Policy: ScopePolicyExact}, anc); err != nil || ok {
		t.Fatalf("exact should deny child, ok=%v err=%v", ok, err)
	}
	// Subtree allows live child and denies re-parented proj2 and cross-tenant.
	if ok, err := CheckKeyScope(context.Background(), proj1, KeyScopeConstraint{BoundScope: orgA, Policy: ScopePolicySubtree}, anc); err != nil || !ok {
		t.Fatalf("subtree should allow child, ok=%v err=%v", ok, err)
	}
	if ok, err := CheckKeyScope(context.Background(), proj2, KeyScopeConstraint{BoundScope: orgA, Policy: ScopePolicySubtree}, anc); err != nil || ok {
		t.Fatalf("subtree should deny unrelated proj2, ok=%v err=%v", ok, err)
	}
	if ok, err := CheckKeyScope(context.Background(), otherTenant, KeyScopeConstraint{BoundScope: orgA, Policy: ScopePolicySubtree}, anc); err != nil || ok {
		t.Fatalf("subtree should deny cross-tenant, ok=%v err=%v", ok, err)
	}
	// Allowlist requires both listed AND still live descendant.
	al := KeyScopeConstraint{BoundScope: orgA, Policy: ScopePolicyAllowlist, Allowlist: []scope.ScopeRef{proj1, proj2}}
	if ok, err := CheckKeyScope(context.Background(), proj1, al, anc); err != nil || !ok {
		t.Fatalf("allowlist should allow proj1, ok=%v err=%v", ok, err)
	}
	if ok, err := CheckKeyScope(context.Background(), proj2, al, anc); err != nil || ok {
		t.Fatalf("allowlist should deny re-parented proj2, ok=%v err=%v", ok, err)
	}
	// Missing ancestry fails closed.
	if _, err := CheckKeyScope(context.Background(), proj1, KeyScopeConstraint{BoundScope: orgA, Policy: ScopePolicySubtree}, nil); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected ErrAuthorityUnavailable, got %v", err)
	}

	// install + KeyScope copies cleanly and rejects invalid scope constraints.
	ctx, err := install(context.Background(), Result{
		Status:    StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: PrincipalService, ID: "apikey:k1"},
		Tenant:    "t1",
		Method:    MethodAPIKey,
		ScopeConstraint: &KeyScopeConstraint{
			BoundScope: orgA,
			Policy:     ScopePolicyAllowlist,
			Allowlist:  []scope.ScopeRef{proj1},
		},
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	got, ok := KeyScope(ctx)
	if !ok || got.BoundScope != orgA || got.Policy != ScopePolicyAllowlist || len(got.Allowlist) != 1 {
		t.Fatalf("KeyScope mismatch: %+v ok=%v", got, ok)
	}

	// WithAnonymous never installs user/service principal.
	anonCtx, err := WithAnonymous(context.Background(), "t1")
	if err != nil {
		t.Fatalf("WithAnonymous: %v", err)
	}
	p, tenant, ok := Identity(anonCtx)
	if !ok || tenant != "t1" || p.Kind != scope.PrincipalAnonymous || p.ID != scope.PrincipalAnonymous {
		t.Fatalf("unexpected anonymous identity: %+v %q %v", p, tenant, ok)
	}
	if _, hasKS := KeyScope(anonCtx); hasKS {
		t.Fatal("anonymous context must not carry KeyScope")
	}
	if _, err := WithAnonymous(context.Background(), ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty tenant expected ErrUnauthenticated, got %v", err)
	}
	// Invalid KeyScopeConstraint branches.
	for _, bad := range []KeyScopeConstraint{
		{BoundScope: scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}, Policy: ScopePolicyExact},
		{BoundScope: orgA, Policy: ScopePolicyExact, Allowlist: []scope.ScopeRef{proj1}},
		{BoundScope: orgA, Policy: ScopePolicyAllowlist},
		{BoundScope: orgA, Policy: ScopePolicyAllowlist, Allowlist: []scope.ScopeRef{otherTenant}},
		{BoundScope: orgA, Policy: KeyScopePolicy("bogus")},
	} {
		if _, err := install(context.Background(), Result{
			Status:          StatusAuthenticated,
			Principal:       scope.PrincipalRef{Kind: PrincipalService, ID: "apikey:k1"},
			Tenant:          "t1",
			Method:          MethodAPIKey,
			ScopeConstraint: &bad,
		}); !errors.Is(err, ErrUnauthenticated) {
			t.Fatalf("invalid constraint %+v expected ErrUnauthenticated, got %v", bad, err)
		}
	}
	// Same scope shortcut & default empty policy.
	if ok, err := CheckKeyScope(context.Background(), orgA, KeyScopeConstraint{BoundScope: orgA}, nil); err != nil || !ok {
		t.Fatalf("same scope check = %v, %v", ok, err)
	}
	// Challenge/Pending error strings.
	if (&ChallengeError{}).Error() != ErrChallengeRequired.Error() || (&PendingError{}).Error() != ErrPending.Error() {
		t.Fatal("error string mismatch")
	}
}
