package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	transporthttp "github.com/pangolin-framework/pangolin/transport/http"
)

type staticHostVerifier struct{ tenant string }

func (staticHostVerifier) Kind() string { return identity.BearerKind }
func (v staticHostVerifier) Verify(_ context.Context, c identity.Credential) (identity.Result, error) {
	if c.Value != "good-token" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u-host"},
		Tenant:    v.tenant,
		Method:    identity.MethodJWT,
	}, nil
}

type noopUOWManager struct{}

func (noopUOWManager) Within(ctx context.Context, _ uow.Options, cb func(context.Context) error) error {
	return cb(ctx)
}
func (noopUOWManager) Current(context.Context) (uow.Scope, bool) { return nil, false }

func TestSingleTenantEndpointsIntegration(t *testing.T) {
	authPipe, err := identity.NewPipeline(staticHostVerifier{tenant: tenancy.DefaultHostTenantID})
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	st, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		Identity: identity.Identity,
		Permission: func(_ context.Context, _ scope.ScopeBinding, perm string) error {
			if perm == "items.read" {
				return nil
			}
			return scope.ErrDenied
		},
	})
	if err != nil {
		t.Fatalf("NewSingleTenant: %v", err)
	}

	cfg := transporthttp.WithSingleTenant(transporthttp.EndpointConfig{
		Timeout:                2 * time.Second,
		MaxBodyBytes:           1 << 20,
		Manager:                noopUOWManager{},
		AuthenticateCredential: authPipe.AuthenticateCredential,
	}, st)
	ep, err := transporthttp.NewEndpoints(cfg)
	if err != nil {
		t.Fatalf("NewEndpoints: %v", err)
	}
	handler, err := transporthttp.QueryEndpoint(ep, func(ctx context.Context, _ transporthttp.QueryInput) (map[string]string, error) {
		b, _ := scope.Current(ctx)
		return map[string]string{"tenant": b.Ref.TenantID, "scope": b.Ref.Kind + ":" + b.Ref.ID}, nil
	}, transporthttp.WithPermission("items.read"))
	if err != nil {
		t.Fatalf("QueryEndpoint: %v", err)
	}

	// 1. Request with NO tenant/scope headers succeeds and binds host scope automatically.
	req := httptest.NewRequest(http.MethodGet, "/items", nil)
	req.Header.Set("Authorization", "Bearer good-token")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}

	// 2. Request attempting to spoof a foreign X-Tenant-ID fails closed (403).
	reqForeign := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqForeign.Header.Set("Authorization", "Bearer good-token")
	reqForeign.Header.Set("X-Tenant-ID", "other-tenant")
	rrForeign := httptest.NewRecorder()
	handler.ServeHTTP(rrForeign, reqForeign)
	if rrForeign.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign X-Tenant-ID, got %d", rrForeign.Code)
	}

	// 3. Request attempting to spoof a foreign X-Scope-Kind fails closed (403).
	reqScope := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqScope.Header.Set("Authorization", "Bearer good-token")
	reqScope.Header.Set("X-Scope-Kind", "org.organization")
	rrScope := httptest.NewRecorder()
	handler.ServeHTTP(rrScope, reqScope)
	if rrScope.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign X-Scope-Kind, got %d", rrScope.Code)
	}

	// 4. Request attempting to spoof a foreign X-Scope-ID fails closed (403).
	reqScopeID := httptest.NewRequest(http.MethodGet, "/items", nil)
	reqScopeID.Header.Set("Authorization", "Bearer good-token")
	reqScopeID.Header.Set("X-Scope-ID", "other-tenant")
	rrScopeID := httptest.NewRecorder()
	handler.ServeHTTP(rrScopeID, reqScopeID)
	if rrScopeID.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign X-Scope-ID, got %d", rrScopeID.Code)
	}

	// 5. SingleTenantResolvers fails closed when SingleTenant or *http.Request is nil.
	rtNil, rsNil := transporthttp.SingleTenantResolvers(nil)
	if _, err := rtNil(context.Background(), req); err != scope.ErrDenied {
		t.Fatalf("nil st resolveTenant = %v", err)
	}
	if _, err := rsNil(context.Background(), req); err != scope.ErrDenied {
		t.Fatalf("nil st resolveScope = %v", err)
	}
	rtValid, rsValid := transporthttp.SingleTenantResolvers(st)
	if _, err := rtValid(context.Background(), nil); err != scope.ErrDenied {
		t.Fatalf("nil req resolveTenant = %v", err)
	}
	if _, err := rsValid(context.Background(), nil); err != scope.ErrDenied {
		t.Fatalf("nil req resolveScope = %v", err)
	}
}
