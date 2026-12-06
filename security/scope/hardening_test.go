package scope

import (
	"context"
	"errors"
	"testing"
)

func TestClearRemovesBindingAndAdmitterWithoutMutatingParent(t *testing.T) {
	if cleared := Clear(nil); cleared == nil {
		t.Fatal("Clear(nil) must return non-nil context")
	}
	resolver := NewTenantResolver(func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	})
	bound, err := resolver.Bind(context.Background(), ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	cleared := Clear(bound)
	if _, ok := Current(cleared); ok {
		t.Fatal("Clear must remove Current binding")
	}
	if _, err := Admit(cleared); !errors.Is(err, ErrDenied) {
		t.Fatalf("Admit on cleared ctx: got %v want ErrDenied", err)
	}
	// Parent context stays intact.
	if b, ok := Current(bound); !ok || b.Principal.ID != "alice" {
		t.Fatalf("parent binding mutated: %+v ok=%v", b, ok)
	}
	if _, err := Admit(bound); err != nil {
		t.Fatalf("parent Admit failed: %v", err)
	}
}

func TestTenantResolverBindWrapsErrDenied(t *testing.T) {
	rNil := NewTenantResolver(nil)
	if _, err := rNil.Bind(context.Background(), ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("nil identity must wrap ErrDenied, got %v", err)
	}
	r := NewTenantResolver(func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	})
	if _, err := r.Bind(nil, ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("nil ctx must wrap ErrDenied, got %v", err)
	}
	if _, err := r.Bind(context.Background(), ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("wrong tenant must wrap ErrDenied, got %v", err)
	}
	rBadKind := NewTenantResolver(func(context.Context) (PrincipalRef, string, bool) {
		return PrincipalRef{Kind: "bot", ID: "alice"}, "t1", true
	})
	if _, err := rBadKind.Bind(context.Background(), ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("invalid principal kind must wrap ErrDenied, got %v", err)
	}
}
