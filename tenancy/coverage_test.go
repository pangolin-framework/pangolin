package tenancy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

type mutableAuthority struct {
	rev string
	err error
}

func (m *mutableAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	return m.rev, nil
}

func TestStaticHostAuthorityEdgeCases(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	// Defaults when empty tenantID and revision.
	auth, err := tenancy.NewStaticHostAuthority("", "")
	if err != nil || auth.TenantID != tenancy.DefaultHostTenantID || auth.Revision != "1" {
		t.Fatalf("NewStaticHostAuthority defaults: auth=%+v err=%v", auth, err)
	}
	// Wildcard tenantID fails scope.Validate.
	if _, err := tenancy.NewStaticHostAuthority("*", "1"); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("NewStaticHostAuthority wildcard: %v", err)
	}

	// Nil receiver / nil ctx / canceled ctx / invalid principal / foreign tenant.
	var nilAuth *tenancy.StaticHostAuthority
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}
	svc := scope.PrincipalRef{Kind: "service", ID: "svc-1"}

	if _, err := nilAuth.Check(ctx, user, "host"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nilAuth.Check: %v", err)
	}
	if _, err := auth.Check(nil, user, "host"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Check nil ctx: %v", err)
	}
	if _, err := auth.Check(canceled, user, "host"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Check canceled: %v", err)
	}
	if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: ""}, "host"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Check empty principal ID: %v", err)
	}
	if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "anon", ID: "x"}, "host"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Check unsupported principal kind: %v", err)
	}
	if _, err := auth.Check(ctx, user, "other"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Check foreign tenant: %v", err)
	}
	if rev, err := auth.Check(ctx, svc, "host"); err != nil || rev != "1" {
		t.Fatalf("Check service principal: rev=%q err=%v", rev, err)
	}
}

func TestSingleTenantEdgeCasesAndRevisionDrift(t *testing.T) {
	ctx := context.Background()
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}
	idReader := func(context.Context) (scope.PrincipalRef, string, bool) {
		return user, "", true // empty tenant in identity binds to fixed host tenant
	}

	// Constructor error paths.
	if _, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{TenantID: "*", Identity: idReader}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("NewSingleTenant wildcard tenant: %v", err)
	}
	if _, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{TenantID: "acme"}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("NewSingleTenant nil Identity: %v", err)
	}

	// Nil receiver guards across all SingleTenant methods.
	var nilST *tenancy.SingleTenant
	if _, err := nilST.ResolveTenant(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nilST.ResolveTenant: %v", err)
	}
	if _, err := nilST.ResolveTenantWithHints(ctx, "", ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nilST.ResolveTenantWithHints: %v", err)
	}
	if _, err := nilST.Bind(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nilST.Bind: %v", err)
	}
	if err := nilST.Authorize(ctx, "p"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nilST.Authorize: %v", err)
	}

	// Custom mutable authority + Resolver()/Registry() accessors + revision drift during Authorize.
	mutAuth := &mutableAuthority{rev: "v1"}
	st, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		TenantID:  "acme",
		Identity:  idReader,
		Authority: mutAuth,
		Permission: func(context.Context, scope.ScopeBinding, string) error {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSingleTenant custom: %v", err)
	}
	if st.Resolver() == nil || st.Registry() == nil {
		t.Fatalf("expected non-nil Resolver and Registry")
	}

	boundCtx, err := st.ResolveAndBind(ctx)
	if err != nil {
		t.Fatalf("ResolveAndBind empty identity tenant: %v", err)
	}
	if err := st.Authorize(boundCtx, "books.read"); err != nil {
		t.Fatalf("Authorize v1: %v", err)
	}

	// Bump authority revision -> Authorize outside UOW re-checks authority and rejects stale binding.
	mutAuth.rev = "v2"
	if err := st.Authorize(boundCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied after authority revision drift, got %v", err)
	}
}
