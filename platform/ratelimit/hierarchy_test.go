package ratelimit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type rlHierarchyProv struct {
	kinds   []string
	parents map[scope.ScopeRef][]scope.ParentLink
}

func (p *rlHierarchyProv) Kinds() []string { return p.kinds }
func (p *rlHierarchyProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "v1"}, nil
}
func (p *rlHierarchyProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p *rlHierarchyProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return p.parents[b.Ref], nil
}

func TestDimensionScopeAndParentOrgAggregateCap(t *testing.T) {
	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	projA := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-a"}
	projB := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-b"}

	hp := &rlHierarchyProv{
		kinds: []string{"tenant", "org.organization", "harbor.project"},
		parents: map[scope.ScopeRef][]scope.ParentLink{
			projA: {{Ref: orgA, EdgeMode: scope.InheritPermissions}},
			projB: {{Ref: orgA, EdgeMode: scope.InheritPermissions}},
		},
	}
	sb, _ := scope.NewRegistryBuilder(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
	sReg, err := sb.Build()
	if err != nil {
		t.Fatal(err)
	}

	clk := clock.NewFake(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	store := ratelimit.NewMemoryStore()
	engine, err := ratelimit.NewEngine(store, []ratelimit.Rule{
		{Name: "per-project", Dimension: ratelimit.DimensionScope, ScopeKind: "harbor.project", Algorithm: ratelimit.FixedWindow, Limit: 2, Window: time.Minute},
		{Name: "org-agg", Dimension: ratelimit.DimensionOrganization, Algorithm: ratelimit.FixedWindow, Limit: 3, Window: time.Minute},
	}, ratelimit.WithClock(clk))
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	handler := ratelimit.Middleware(engine, ratelimit.WithScopeAncestry(sReg))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	call := func(ref scope.ScopeRef) int {
		ctx, _ := sReg.Bind(context.Background(), ref)
		req := httptest.NewRequest(http.MethodGet, "/v2/pull", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	// proj-a: 1st ok, 2nd ok, 3rd 429 (per-project limit 2)
	if got := call(projA); got != http.StatusOK {
		t.Fatalf("projA #1 = %d", got)
	}
	if got := call(projA); got != http.StatusOK {
		t.Fatalf("projA #2 = %d", got)
	}
	if got := call(projA); got != http.StatusTooManyRequests {
		t.Fatalf("projA #3 expected 429, got %d", got)
	}
	// proj-b: 1st ok (org total = 3), 2nd 429 (org aggregate cap = 3!)
	if got := call(projB); got != http.StatusOK {
		t.Fatalf("projB #1 expected 200, got %d", got)
	}
	if got := call(projB); got != http.StatusTooManyRequests {
		t.Fatalf("projB #2 expected 429 from parent org cap, got %d", got)
	}
}
