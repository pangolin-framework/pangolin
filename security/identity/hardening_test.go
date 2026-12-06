package identity

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestImpersonateClearsStaleScopeAndRegisteredCleaners(t *testing.T) {
	pipe, err := NewPipeline(stubVerifier{res: Result{
		Status:    StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: PrincipalUser, ID: "admin-1"},
		Tenant:    "t1",
		Method:    MethodJWT,
	}})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}

	// Bind an admin scope on adminCtx.
	resolver := scope.NewTenantResolver(Identity)
	boundAdminCtx, err := resolver.Bind(adminCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// Register a downstream ambient context cleaner (plus nil cleaner no-op).
	downstreamVar := ambient.New[string]()
	RegisterContextCleaner(nil)
	RegisterContextCleaner(func(ctx context.Context) context.Context {
		return downstreamVar.Clear(ctx)
	})
	boundAdminCtx = downstreamVar.With(boundAdminCtx, "admin-session-binding")

	imp := &Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}
	impCtx, err := imp.Impersonate(boundAdminCtx, ImpersonationRequest{
		Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"},
		Tenant: "t1",
		Reason: "ticket-99",
	})
	if err != nil {
		t.Fatalf("Impersonate: %v", err)
	}

	// Stale scope binding, admitter, and downstream binding MUST be cleared on impCtx.
	if _, ok := scope.Current(impCtx); ok {
		t.Fatal("stale scope binding survived impersonation")
	}
	if _, err := scope.Admit(impCtx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("stale scope admitter survived impersonation: %v", err)
	}
	if _, ok := downstreamVar.Current(impCtx); ok {
		t.Fatal("stale downstream ambient var survived impersonation")
	}

	// Original adminCtx must remain untouched (immutable CoW).
	if b, ok := scope.Current(boundAdminCtx); !ok || b.Principal.ID != "admin-1" {
		t.Fatalf("original adminCtx scope was mutated: %+v ok=%v", b, ok)
	}
	if v, ok := downstreamVar.Current(boundAdminCtx); !ok || v != "admin-session-binding" {
		t.Fatalf("original adminCtx downstream var mutated: %q ok=%v", v, ok)
	}
}

func TestImpersonateAdversarialInputsAndCancellation(t *testing.T) {
	pipe, _ := NewPipeline(stubVerifier{res: Result{
		Status:    StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: PrincipalUser, ID: "admin-1"},
		Tenant:    "t1",
		Method:    MethodJWT,
	}})
	adminCtx, _ := pipe.Authenticate(context.Background(), "tok")

	imp := &Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}

	// Nil receiver / nil ctx / unauthenticated ctx / canceled ctx.
	var nilImp *Impersonator
	if _, err := nilImp.Impersonate(adminCtx, ImpersonationRequest{}); !errors.Is(err, ErrImpersonationDenied) {
		t.Fatalf("nil impersonator: %v", err)
	}
	if _, err := imp.Impersonate(nil, ImpersonationRequest{}); !errors.Is(err, ErrImpersonationDenied) {
		t.Fatalf("nil ctx: %v", err)
	}
	if _, err := imp.Impersonate(context.Background(), ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1", Reason: "r"}); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("unauthenticated ctx: %v", err)
	}
	canceled, cancel := context.WithCancel(adminCtx)
	cancel()
	if _, err := imp.Impersonate(canceled, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1", Reason: "r"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx: %v", err)
	}

	// Hostile Target.ID (whitespace / untrimmed), wildcard Tenant, invalid principal kind.
	badReqs := []struct {
		name string
		req  ImpersonationRequest
	}{
		{"empty_id", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: ""}, Tenant: "t1", Reason: "r"}},
		{"leading_space_id", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: " bob"}, Tenant: "t1", Reason: "r"}},
		{"trailing_space_id", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob "}, Tenant: "t1", Reason: "r"}},
		{"embedded_space_id", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob smith"}, Tenant: "t1", Reason: "r"}},
		{"tab_id", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob\t"}, Tenant: "t1", Reason: "r"}},
		{"wildcard_tenant", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "*", Reason: "r"}},
		{"empty_tenant", ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "   ", Reason: "r"}},
		{"invalid_kind", ImpersonationRequest{Target: scope.PrincipalRef{Kind: "bot", ID: "bob"}, Tenant: "t1", Reason: "r"}},
	}
	for _, tc := range badReqs {
		if _, err := imp.Impersonate(adminCtx, tc.req); !errors.Is(err, ErrImpersonationDenied) {
			t.Fatalf("%s: expected ErrImpersonationDenied, got %v", tc.name, err)
		}
	}

	// Authorization error returns ErrImpersonationDenied.
	denyImp := &Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return scope.ErrDenied },
		Audit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			t.Fatal("audit must not run on deny")
			return nil
		},
	}
	if _, err := denyImp.Impersonate(adminCtx, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1", Reason: "r"}); !errors.Is(err, ErrImpersonationDenied) {
		t.Fatalf("deny authorize: %v", err)
	}

	// Cancellation during Authorize prevents Audit and fails closed.
	authCancelCtx, cancelAuth := context.WithCancel(adminCtx)
	authCancelImp := &Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error {
			cancelAuth()
			return nil
		},
		Audit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			t.Fatal("audit must not run after cancel in Authorize")
			return nil
		},
	}
	if _, err := authCancelImp.Impersonate(authCancelCtx, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1", Reason: "r"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel in Authorize: got %v want context.Canceled", err)
	}

	// Cancellation during Audit fails closed and never installs identity.
	auditCancelCtx, cancelAudit := context.WithCancel(adminCtx)
	auditCancelImp := &Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			cancelAudit()
			return nil
		},
	}
	if _, err := auditCancelImp.Impersonate(auditCancelCtx, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1", Reason: "r"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel in Audit: got %v want context.Canceled", err)
	}
}

func TestImpersonateConcurrent(t *testing.T) {
	pipe, _ := NewPipeline(stubVerifier{res: Result{
		Status:    StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: PrincipalUser, ID: "admin-1"},
		Tenant:    "t1",
		Method:    MethodJWT,
	}})
	adminCtx, _ := pipe.Authenticate(context.Background(), "tok")
	imp := &Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}
	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-start
			gotCtx, err := imp.Impersonate(adminCtx, ImpersonationRequest{
				Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"},
				Tenant: "t1",
				Reason: "support",
			})
			if err != nil {
				t.Errorf("concurrent Impersonate: %v", err)
				return
			}
			if !IsImpersonating(gotCtx) {
				t.Errorf("expected impersonating context")
			}
		}()
	}
	close(start)
	wg.Wait()
}
