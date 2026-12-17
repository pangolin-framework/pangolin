package identity

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestDelegationRequiresTrustedProvenance(t *testing.T) {
	r := Result{Method: MethodAPIKey, Tenant: "t", Principal: scope.PrincipalRef{Kind: PrincipalUser, ID: "u"}}
	if _, err := install(t.Context(), r); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	r.Delegation = &KeyDelegation{ID: "key", Scope: scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"}}
	if _, err := install(t.Context(), r); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal(err)
	}
	r.Delegation.Check = func(context.Context, string) error { return nil }
	c, err := install(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	r.Delegation.ID = "changed"
	if id, _, ok := DelegatedKey(c); !ok || id != "key" {
		t.Fatal(id, ok)
	}
	if err := CheckDelegation(c, "read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("missing binding", err)
	}
}

func TestReviewAPIKeyCannotBecomeSession(t *testing.T) {
	user := scope.PrincipalRef{Kind: PrincipalUser, ID: "owner"}
	actor := scope.PrincipalRef{Kind: PrincipalService, ID: "api"}
	for _, r := range []Result{
		{Method: "session", Principal: user},
		{Method: MethodAPIKey, Principal: actor, Assurances: []string{"apikey", "apikey:lost"}},
		{Method: MethodAPIKey, Principal: actor, Assurances: []string{"apikey:wrong"}, Delegation: &KeyDelegation{ID: "k", Scope: scope.ScopeRef{Kind: "tenant", ID: "t", TenantID: "t"}, Check: func(context.Context, string) error { return nil }}},
		{Method: MethodAPIKey, Principal: scope.PrincipalRef{Kind: PrincipalService, ID: "apikey:"}},
		{Method: MethodAPIKey, Principal: actor, Actor: &user},
	} {
		r.Tenant = "t"
		r.Status = StatusAuthenticated
		pipe, err := NewPipeline(&fakeVerifier{kind: APIKeyKind, result: r})
		if err != nil {
			t.Fatal(err)
		}
		got, err := pipe.AuthenticateCredential(t.Context(), Credential{Kind: APIKeyKind, Value: "test"})
		if got != nil || !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("accepted mismatched method or actor: method=%s actor=%v", r.Method, r.Actor)
		}
	}
}

func TestReviewAPIKeyServiceIdentity(t *testing.T) {
	delegated := &KeyDelegation{ID: "k", Scope: scope.ScopeRef{Kind: "tenant", ID: "t", TenantID: "t"}, Check: func(context.Context, string) error { return scope.ErrDenied }}
	for _, r := range []Result{
		{Principal: scope.PrincipalRef{Kind: PrincipalService, ID: "ci-bot"}},
		{Principal: scope.PrincipalRef{Kind: PrincipalService, ID: "apikey:k"}},
		{Principal: scope.PrincipalRef{Kind: PrincipalService, ID: "creator"}, Delegation: delegated},
	} {
		r.Status, r.Method, r.Tenant = StatusAuthenticated, MethodAPIKey, "t"
		pipe, err := NewPipeline(&fakeVerifier{kind: APIKeyKind, result: r})
		if err != nil {
			t.Fatal(err)
		}
		c, err := pipe.AuthenticateCredential(t.Context(), Credential{Kind: APIKeyKind, Value: "credential"})
		if err != nil {
			t.Fatal(err)
		}
		if p, _, ok := Identity(c); !ok || p != r.Principal {
			t.Fatal("lost principal", p)
		}
		if _, _, ok := DelegatedKey(c); ok != (r.Delegation != nil) {
			t.Fatal("delegation status changed")
		}
	}
}
