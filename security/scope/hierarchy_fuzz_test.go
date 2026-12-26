package scope_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type fuzzHierProv struct {
	kind  string
	edges map[scope.ScopeRef][]scope.ParentLink
}

func (p fuzzHierProv) Kinds() []string { return []string{p.kind} }
func (p fuzzHierProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "1"}, nil
}
func (p fuzzHierProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p fuzzHierProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return p.edges[b.Ref], nil
}

func FuzzScopeAncestryChain(f *testing.F) {
	f.Add(uint8(3), uint8(0), false)
	f.Add(uint8(10), uint8(1), true)
	f.Add(uint8(5), uint8(2), true)

	f.Fuzz(func(t *testing.T, depth, modeByte uint8, addCycle bool) {
		n := int(depth % 12)
		if n < 1 {
			n = 1
		}
		mode := scope.GovernanceOnly
		if modeByte%2 == 1 {
			mode = scope.InheritPermissions
		}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
		}
		rb, err := scope.NewRegistryBuilder(idFn)
		if err != nil {
			return
		}
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		edges := map[scope.ScopeRef][]scope.ParentLink{}
		leaf := scope.ScopeRef{TenantID: "t-1", Kind: "lvl", ID: "n0"}
		for i := 0; i < n; i++ {
			cur := scope.ScopeRef{TenantID: "t-1", Kind: "lvl", ID: "n" + string(rune('0'+i))}
			parent := scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"}
			if i+1 < n {
				parent = scope.ScopeRef{TenantID: "t-1", Kind: "lvl", ID: "n" + string(rune('0'+i+1))}
			} else if addCycle {
				parent = leaf
			}
			edges[cur] = []scope.ParentLink{{Ref: parent, EdgeMode: mode}}
		}
		_ = rb.RegisterKind(scope.KindRegistration{
			Kind:     "lvl",
			Provider: fuzzHierProv{kind: "lvl", edges: edges},
			Parents: []scope.ParentEdge{
				{ParentKind: "lvl", Mode: mode, Optional: true},
				{ParentKind: "tenant", Mode: scope.GovernanceOnly},
			},
		})
		reg, err := rb.Build()
		if err != nil {
			// Static cycles or invalid depth MUST fail cleanly without panic.
			return
		}
		anc, err := reg.Ancestors(context.Background(), scope.ScopeBinding{Ref: leaf, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}, AuthorityRevision: "1"})
		if err == nil {
			if len(anc) > scope.MaxTotalAncestors+1 {
				t.Fatalf("ancestor count %d exceeded bound", len(anc))
			}
			if len(anc) == 0 || anc[len(anc)-1].Ref.Kind != "tenant" {
				t.Fatalf("tenant root missing from ancestry: %+v", anc)
			}
		}
	})
}
