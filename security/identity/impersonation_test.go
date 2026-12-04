package identity

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubVerifier struct {
	res Result
}

func (s stubVerifier) Kind() string { return BearerKind }
func (s stubVerifier) Verify(context.Context, Credential) (Result, error) {
	return s.res, nil
}

func TestImpersonator(t *testing.T) {
	pipe, err := NewPipeline(stubVerifier{res: Result{
		Status:     StatusAuthenticated,
		Principal:  scope.PrincipalRef{Kind: PrincipalUser, ID: "admin-1"},
		Tenant:     "t1",
		Method:     MethodJWT,
		Assurances: []string{"pwd", "mfa"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx, err := pipe.Authenticate(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}

	var audited bool
	imp := &Impersonator{
		Authorize: func(_ context.Context, actor, target scope.PrincipalRef, tenant string) error {
			if actor.ID != "admin-1" || target.ID != "bob" || tenant != "t1" {
				return scope.ErrDenied
			}
			return nil
		},
		Audit: func(_ context.Context, actor, target scope.PrincipalRef, tenant, reason string) error {
			audited = true
			return nil
		},
	}

	// Missing reason or self-impersonation fails closed.
	if _, err := imp.Impersonate(adminCtx, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1"}); !errors.Is(err, ErrImpersonationDenied) {
		t.Fatalf("missing reason = %v", err)
	}
	if _, err := imp.Impersonate(adminCtx, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "admin-1"}, Tenant: "t1", Reason: "self"}); !errors.Is(err, ErrImpersonationDenied) {
		t.Fatalf("self impersonation = %v", err)
	}

	// Audit failure fails closed.
	failAudit := &Impersonator{
		Authorize: imp.Authorize,
		Audit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return errors.New("db down")
		},
	}
	if _, err := failAudit.Impersonate(adminCtx, ImpersonationRequest{Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"}, Tenant: "t1", Reason: "support #42"}); !errors.Is(err, ErrImpersonationAuditFailed) {
		t.Fatalf("audit fail = %v", err)
	}

	// Valid impersonation installs Subject + Actor and audits.
	impCtx, err := imp.Impersonate(adminCtx, ImpersonationRequest{
		Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "bob"},
		Tenant: "t1",
		Reason: "support ticket #42",
	})
	if err != nil {
		t.Fatalf("Impersonate: %v", err)
	}
	if !audited || !IsImpersonating(impCtx) {
		t.Fatal("expected audited impersonation context")
	}
	subj, tenant, ok := Identity(impCtx)
	if !ok || subj.ID != "bob" || tenant != "t1" {
		t.Fatalf("Subject = (%+v, %q, %v)", subj, tenant, ok)
	}
	actor, ok := Actor(impCtx)
	if !ok || actor.ID != "admin-1" {
		t.Fatalf("Actor = (%+v, %v)", actor, ok)
	}
	method, _, _ := Method(impCtx)
	if method != MethodImpersonation {
		t.Fatalf("Method = %q, want %q", method, MethodImpersonation)
	}

	// Chained impersonation is strictly rejected.
	if _, err := imp.Impersonate(impCtx, ImpersonationRequest{
		Target: scope.PrincipalRef{Kind: PrincipalUser, ID: "carol"},
		Tenant: "t1",
		Reason: "chained",
	}); !errors.Is(err, ErrImpersonationDenied) {
		t.Fatalf("chained impersonation = %v, want ErrImpersonationDenied", err)
	}
}
