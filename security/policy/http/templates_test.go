package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type repoScopeProvider struct{}

func (repoScopeProvider) Kinds() []string { return []string{"git.repo"} }
func (repoScopeProvider) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "1"}, nil
}
func (repoScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestRoleTemplateManagementHTTP(t *testing.T) {
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "ci.deploy.prod", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "tenant.only", Group: "tenant", AllowedScopeKinds: []string{"tenant"}})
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
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: "user:admin", Permission: perm, Decision: policy.Allow,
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

	// Create template.
	req := httptest.NewRequest(http.MethodPost, "/role-templates/git.repo", bytes.NewBufferString(`{"id":"git.writer","name":"Writer","description":"d1"}`)).WithContext(adminCtx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST role-template = %d body=%s", rec.Code, rec.Body.String())
	}

	// Update template with valid expected_version.
	req = httptest.NewRequest(http.MethodPut, "/role-templates/git.repo/git.writer", bytes.NewBufferString(`{"name":"Repo Writer","description":"d2","expected_version":1}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT role-template = %d body=%s", rec.Code, rec.Body.String())
	}

	// Stale expected_version returns 409.
	req = httptest.NewRequest(http.MethodPut, "/role-templates/git.repo/git.writer", bytes.NewBufferString(`{"name":"Stale","expected_version":1}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale PUT role-template = %d, want 409", rec.Code)
	}

	// Grant git.repo-only permission from tenant scope succeeds!
	req = httptest.NewRequest(http.MethodPut, "/role-templates/git.repo/git.writer/grants", bytes.NewBufferString(`{"permission":"ci.deploy.prod","decision":"allow"}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT grant = %d body=%s", rec.Code, rec.Body.String())
	}

	// Grant tenant-only permission on git.repo template is rejected (400).
	req = httptest.NewRequest(http.MethodPut, "/role-templates/git.repo/git.writer/grants", bytes.NewBufferString(`{"permission":"tenant.only","decision":"allow"}`)).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched scope kind grant = %d, want 400", rec.Code)
	}

	// List templates & grants.
	req = httptest.NewRequest(http.MethodGet, "/role-templates/git.repo", nil).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET role-templates = %d", rec.Code)
	}
	var tplResp struct {
		RoleTemplates []policy.RoleTemplate `json:"role_templates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tplResp); err != nil || len(tplResp.RoleTemplates) != 1 {
		t.Fatalf("unexpected templates payload: %s err=%v", rec.Body.String(), err)
	}
	req = httptest.NewRequest(http.MethodGet, "/role-templates/git.repo/git.writer/grants", nil).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET role-template grants = %d", rec.Code)
	}

	// Non-tenant caller cannot access template endpoints.
	repoReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}, repoScopeProvider{})
	repoCtx, _ := repoReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"})
	req = httptest.NewRequest(http.MethodGet, "/role-templates/git.repo", nil).WithContext(repoCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-tenant GET role-templates = %d, want 403", rec.Code)
	}

	// Delete template.
	req = httptest.NewRequest(http.MethodDelete, "/role-templates/git.repo/git.writer", nil).WithContext(adminCtx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE role-template = %d body=%s", rec.Code, rec.Body.String())
	}
}
