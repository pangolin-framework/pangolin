package organization_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	slorg "github.com/pangolin-framework/pangolin/modules/sharelink/organization"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestResolveDelegatedScopeAndConflicts(t *testing.T) {
	ctx := context.Background()
	if _, err := slorg.ResolveDelegatedScope(ctx, nil); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatal(err)
	}
	o1 := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"}
	o2 := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-2"}
	if _, err := slorg.ResolveDelegatedScope(ctx, []sharelink.Grant{
		{LinkID: "l1", Owner: o1},
		{LinkID: "l2", Owner: o2},
	}); !errors.Is(err, sharelink.ErrScopeConflict) {
		t.Fatalf("conflicting org grants = %v, want ErrScopeConflict", err)
	}
	b, err := slorg.ResolveDelegatedScope(ctx, []sharelink.Grant{{LinkID: "l1", Owner: o1}})
	if err != nil || b.Ref != o1 || b.Principal.Kind != scope.PrincipalAnonymous {
		t.Fatalf("ResolveDelegatedScope = (%+v, %v)", b, err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "bob"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	bobCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	b2, err := slorg.ResolveDelegatedScope(bobCtx, []sharelink.Grant{{LinkID: "l1", Owner: o1}, {LinkID: "l2", Owner: o1}})
	if err != nil || b2.Principal.ID != "bob" {
		t.Fatalf("authenticated ResolveDelegatedScope = (%+v, %v)", b2, err)
	}
	if _, err := slorg.ResolveDelegatedScope(ctx, []sharelink.Grant{{LinkID: "l1", Owner: scope.ScopeRef{}}}); err == nil {
		t.Fatal("invalid owner should fail")
	}
}
