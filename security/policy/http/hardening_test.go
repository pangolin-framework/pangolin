package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

type panicOnReadBody struct {
	t *testing.T
}

func (p panicOnReadBody) Read([]byte) (int, error) {
	p.t.Errorf("request body was read before authorization check!")
	return 0, errors.New("should not be read")
}

func (panicOnReadBody) Close() error { return nil }

func TestHandlerSentinelErrorMapping(t *testing.T) {
	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(policy.RegisterManagementPermissions))
	mgr, _ := policy.NewManager(policy.NewMemoryGrantStore(), reg, nil)

	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"unauthenticated", identity.ErrUnauthenticated, http.StatusUnauthorized, identity.ErrUnauthenticated.Error()},
		{"challenge", identity.ErrChallengeRequired, http.StatusUnauthorized, identity.ErrChallengeRequired.Error()},
		{"pending", identity.ErrPending, http.StatusUnauthorized, identity.ErrPending.Error()},
		{"denied", scope.ErrDenied, http.StatusForbidden, scope.ErrDenied.Error()},
		{"cookie_unsafe", transport.ErrCookieUnsafeMethod, http.StatusForbidden, transport.ErrCookieUnsafeMethod.Error()},
		{"authority_unavailable", scope.ErrAuthorityUnavailable, http.StatusServiceUnavailable, scope.ErrAuthorityUnavailable.Error()},
		{"body_too_large", transport.ErrBodyTooLarge, http.StatusRequestEntityTooLarge, transport.ErrBodyTooLarge.Error()},
		{"max_bytes_err", &http.MaxBytesError{Limit: 10}, http.StatusRequestEntityTooLarge, transport.ErrBodyTooLarge.Error()},
		{"scope_invalid", scope.ErrInvalid, http.StatusBadRequest, scope.ErrInvalid.Error()},
		{"scope_required", scope.ErrRequired, http.StatusBadRequest, scope.ErrRequired.Error()},
		{"scope_hint_conflict", scope.ErrHintConflict, http.StatusBadRequest, scope.ErrHintConflict.Error()},
		{"scope_kind_unsupported", scope.ErrKindUnsupported, http.StatusBadRequest, scope.ErrKindUnsupported.Error()},
		{"tenancy_hint_conflict", tenancy.ErrHintConflict, http.StatusBadRequest, tenancy.ErrHintConflict.Error()},
		{"ambiguous_cred", transport.ErrAmbiguousCredential, http.StatusBadRequest, transport.ErrAmbiguousCredential.Error()},
		{"validation", transport.ErrValidation, http.StatusBadRequest, transport.ErrValidation.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := policyhttp.NewHandler(policyhttp.Options{
				Manager: mgr,
				ResolveContext: func(*http.Request) (context.Context, error) {
					return nil, fmt.Errorf("wrapped: %w", tc.err)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/roles", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
				t.Fatalf("got (%d, %s), want (%d, %q)", rec.Code, rec.Body.String(), tc.status, tc.code)
			}
		})
	}
}

func TestHandlerAuthorizesBeforeDecodingBody(t *testing.T) {
	reg, _ := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "books.read", Group: "books"})
			return nil
		}),
	)
	store := policy.NewMemoryGrantStore()
	mgr, _ := policy.NewManager(store, reg, nil)
	h, err := policyhttp.NewHandler(policyhttp.Options{Manager: mgr, MaxBodyBytes: 64})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindUser(t, "alice") // No permissions.manage!

	routes := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/permissions/grants"},
		{http.MethodPost, "/roles"},
		{http.MethodPut, "/roles/editor"},
		{http.MethodPost, "/roles/editor/assignments"},
		{http.MethodDelete, "/roles/editor/assignments"},
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			// Body that fails test if read at all -> proves authz runs strictly before decode!
			req := httptest.NewRequest(rt.method, rt.path, panicOnReadBody{t: t}).WithContext(aliceCtx)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s unauthorized: got %d want 403 body=%s", rt.method, rt.path, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHandlerOversizedBodyReturns413(t *testing.T) {
	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(policy.RegisterManagementPermissions))
	store := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	_ = store.SetGrant(context.Background(), policy.Grant{
		Scope:       t1,
		Provider:    policy.ProviderUser,
		ProviderKey: "user:admin",
		Permission:  policy.PermissionPermissionsManage,
		Decision:    policy.Allow,
	})
	mgr, _ := policy.NewManager(store, reg, nil)
	h, _ := policyhttp.NewHandler(policyhttp.Options{Manager: mgr, MaxBodyBytes: 32})
	adminCtx := bindUser(t, "admin")

	req := httptest.NewRequest(http.MethodPut, "/permissions/grants", strings.NewReader(`{"provider":"user","provider_key":"`+strings.Repeat("x", 100)+`"}`)).WithContext(adminCtx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), transport.ErrBodyTooLarge.Error()) {
		t.Fatalf("oversized body: got (%d, %s), want 413 %s", rec.Code, rec.Body.String(), transport.ErrBodyTooLarge.Error())
	}
}
