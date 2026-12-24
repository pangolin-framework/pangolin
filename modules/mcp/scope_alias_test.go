package mcp_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type mcpCustomScopeProv struct{}

func (mcpCustomScopeProv) Kinds() []string { return []string{"tenant", "harbor.project"} }
func (mcpCustomScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "v1"}, nil
}
func (mcpCustomScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type mcpVerifierStub struct{}

func (mcpVerifierStub) Kind() string { return identity.BearerKind }
func (mcpVerifierStub) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"},
		Tenant:    "t1",
		Method:    identity.MethodJWT,
	}, nil
}

func TestScopeModeMultiScopeBindsCustomKind(t *testing.T) {
	pipe, err := identity.NewPipeline(mcpVerifierStub{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := pipe.AuthenticateCredential(context.Background(), identity.Credential{Kind: identity.BearerKind, Value: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(identity.Identity, mcpCustomScopeProv{})
	if err != nil {
		t.Fatal(err)
	}
	sel := mcp.ScopeSelector{Mode: mcp.ScopeModeMultiScope}
	desc := aitools.ToolDescriptor{Name: "artifacts.list", AllowedScopeKinds: []string{"harbor.project"}}
	bound, stripped, err := sel.ResolveAndBind(ctx, reg, desc, nil, nil, []byte(`{"_pangolin_scope":{"kind":"harbor.project","id":"proj-1"},"limit":10}`))
	if err != nil {
		t.Fatalf("ResolveAndBind: %v", err)
	}
	b, ok := scope.Current(bound)
	if !ok || b.Ref != (scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-1"}) {
		t.Fatalf("unexpected binding: %+v ok=%v", b, ok)
	}
	if string(stripped) != `{"limit":10}` {
		t.Fatalf("unexpected stripped args: %s", stripped)
	}
}
