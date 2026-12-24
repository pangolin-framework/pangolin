package aiworkspace

import (
	"context"
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type aiAncStub struct {
	ancs map[scope.ScopeRef][]scope.AncestorNode
}

func (a aiAncStub) Ancestors(_ context.Context, b scope.ScopeBinding) ([]scope.AncestorNode, error) {
	return a.ancs[b.Ref], nil
}
func (aiAncStub) ParallelConflict(string) scope.ParallelConflictMode { return scope.ParallelDenyWins }

func TestPolicyResolverBuildScopeChainWithCustomAncestry(t *testing.T) {
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	org := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "acme"}
	proj := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-1"}
	env := scope.ScopeRef{TenantID: "t1", Kind: "workspace.env", ID: "prod"}

	r := &PolicyResolver{
		ScopeAncestry: aiAncStub{ancs: map[scope.ScopeRef][]scope.AncestorNode{
			env: {{Ref: proj, PositiveReachable: true}, {Ref: org, PositiveReachable: true}},
		}},
	}
	got, err := r.buildScopeChain(context.Background(), scope.ScopeBinding{Ref: env})
	if err != nil {
		t.Fatalf("buildScopeChain: %v", err)
	}
	want := []scope.ScopeRef{env, proj, org, t1, {}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chain = %v, want %v", got, want)
	}
}
