package tenancy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func TestSingleTenantPresetLifecycleAndFailClosed(t *testing.T) {
	ctx := context.Background()
	user := scope.PrincipalRef{Kind: "user", ID: "admin-1"}

	var currentTenant string
	var currentPrincipal scope.PrincipalRef
	var hasIdentity bool
	idReader := func(context.Context) (scope.PrincipalRef, string, bool) {
		return currentPrincipal, currentTenant, hasIdentity
	}

	preset, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		Identity: idReader,
		Permission: func(_ context.Context, b scope.ScopeBinding, perm string) error {
			if b.Ref.TenantID == tenancy.DefaultHostTenantID && perm == "books.read" {
				return nil
			}
			return scope.ErrDenied
		},
	})
	if err != nil {
		t.Fatalf("NewSingleTenant: %v", err)
	}
	if preset.TenantID() != tenancy.DefaultHostTenantID {
		t.Fatalf("TenantID=%q", preset.TenantID())
	}
	if preset.ScopeRef() != (scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}) {
		t.Fatalf("unexpected ScopeRef: %+v", preset.ScopeRef())
	}

	// 1. Unauthenticated fails closed.
	hasIdentity = false
	if _, err := preset.ResolveAndBind(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without identity, got %v", err)
	}

	// 2. Credential stamped for a foreign tenant fails closed.
	hasIdentity = true
	currentPrincipal = user
	currentTenant = "tenant-other"
	if _, err := preset.ResolveAndBind(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for foreign tenant credential, got %v", err)
	}

	// 3. Host credential resolves and binds without any tenant hint.
	currentTenant = tenancy.DefaultHostTenantID
	boundCtx, err := preset.ResolveAndBind(ctx)
	if err != nil {
		t.Fatalf("ResolveAndBind: %v", err)
	}
	binding, ok := scope.Current(boundCtx)
	if !ok || binding.Ref != preset.ScopeRef() || binding.Principal != user {
		t.Fatalf("unexpected binding: ok=%v b=%+v", ok, binding)
	}
	if err := preset.Authorize(boundCtx, "books.read"); err != nil {
		t.Fatalf("Authorize allowed perm: %v", err)
	}
	if err := preset.Authorize(boundCtx, "books.delete"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for ungranted perm, got %v", err)
	}

	// 4. Foreign tenant header hint fails closed.
	if _, err := preset.ResolveTenantWithHints(ctx, "", "tenant-foreign"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied for foreign hint, got %v", err)
	}
	// Matching host hint succeeds.
	if _, err := preset.ResolveTenantWithHints(ctx, "", "host"); err != nil {
		t.Fatalf("expected matching hint to succeed, got %v", err)
	}
}
