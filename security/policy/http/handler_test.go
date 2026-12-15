package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type staticProvider struct{}

func (staticProvider) Kinds() []string { return []string{"tenant"} }
func (staticProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "1"}, nil
}
func (staticProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindUser(t *testing.T, userID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, "t1", true
	}, staticProvider{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestPermissionManagementHTTP(t *testing.T) {
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "books.read", Group: "books"})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	for _, perm := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
		_ = store.SetGrant(context.Background(), policy.Grant{
			Scope:       t1,
			Provider:    policy.ProviderUser,
			ProviderKey: "user:admin",
			Permission:  perm,
			Decision:    policy.Allow,
		})
	}
	mgr, err := policy.NewManager(store, reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := policyhttp.NewHandler(policyhttp.Options{Manager: mgr})
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindUser(t, "admin")
	aliceCtx := bindUser(t, "alice")

	// Missing scope fails closed with 403 and admin security headers.
	req := httptest.NewRequest(http.MethodGet, "/permissions/definitions", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unbound status = %d, want 403", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected admin Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}

	// Create role.
	req = httptest.NewRequest(http.MethodPost, "/roles", bytes.NewBufferString(`{"id":"reader","name":"Reader","description":"can read"}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /roles status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Grant books.read to reader.
	req = httptest.NewRequest(http.MethodPut, "/permissions/grants", bytes.NewBufferString(`{"provider":"role","provider_key":"reader","permission":"books.read","decision":"allow"}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /permissions/grants status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Undefined permission returns 400.
	req = httptest.NewRequest(http.MethodPut, "/permissions/grants", bytes.NewBufferString(`{"provider":"role","provider_key":"reader","permission":"ghost.perm","decision":"allow"}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("undefined permission status = %d, want 400", rec.Code)
	}

	// Assign role to alice.
	req = httptest.NewRequest(http.MethodPost, "/roles/reader/assignments", bytes.NewBufferString(`{"principal":{"kind":"user","id":"alice"}}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /roles/reader/assignments status = %d body=%s", rec.Code, rec.Body.String())
	}

	// Alice queries effective permissions.
	req = httptest.NewRequest(http.MethodGet, "/permissions/effective", nil).WithContext(aliceCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /permissions/effective status = %d", rec.Code)
	}
	var eff struct {
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &eff); err != nil || len(eff.Permissions) != 1 || eff.Permissions[0] != "books.read" {
		t.Fatalf("effective = %+v err=%v", eff, err)
	}

	// Deleting role in use returns 409.
	req = httptest.NewRequest(http.MethodDelete, "/roles/reader", nil).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("DELETE in-use role status = %d, want 409", rec.Code)
	}
}

type unavailableReader struct{}

func (unavailableReader) Authorize(_ context.Context, code string) error {
	if code == policy.PermissionPermissionsRead {
		return fmt.Errorf("private authority failure: %w", scope.ErrAuthorityUnavailable)
	}
	return nil
}

func TestEffectivePermissionsAuthorityFailure(t *testing.T) {
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(policy.RegisterManagementPermissions))
	if err != nil {
		t.Fatal(err)
	}
	m, err := policy.NewManager(policy.NewMemoryGrantStore(), reg, unavailableReader{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := policyhttp.NewHandler(policyhttp.Options{Manager: m})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(bindUser(t, "alice"), http.MethodGet, "/permissions/effective", nil))
	if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "private") || strings.Contains(rec.Body.String(), policy.PermissionPermissionsManage) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
