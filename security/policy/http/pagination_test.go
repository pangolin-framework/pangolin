package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestPolicyHTTPListRolesPagination(t *testing.T) {
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(policy.RegisterManagementPermissions))
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	for _, perm := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
		_ = store.SetGrant(context.Background(), policy.Grant{
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: "user:admin",
			Permission: perm, Decision: policy.Allow,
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
	for _, id := range []string{"r1", "r2", "r3"} {
		if _, err := mgr.CreateRole(adminCtx, id, "Role "+id, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Cursor traversal.
	req := httptest.NewRequest(http.MethodGet, "/roles?limit=2", nil).WithContext(adminCtx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /roles?limit=2: %d %s", rec.Code, rec.Body.String())
	}
	var p1 struct {
		Roles      []policy.Role `json:"roles"`
		Total      int64         `json:"total"`
		HasMore    bool          `json:"has_more"`
		NextCursor string        `json:"next_cursor"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p1)
	if p1.Total != 3 || !p1.HasMore || p1.NextCursor == "" || len(p1.Roles) != 2 {
		t.Fatalf("unexpected p1: %+v", p1)
	}
	req2 := httptest.NewRequest(http.MethodGet, "/roles?limit=2&cursor="+p1.NextCursor, nil).WithContext(adminCtx)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /roles cursor: %d %s", rec2.Code, rec2.Body.String())
	}
	// Offset query.
	reqOff := httptest.NewRequest(http.MethodGet, "/roles?limit=2&offset=1", nil).WithContext(adminCtx)
	recOff := httptest.NewRecorder()
	h.ServeHTTP(recOff, reqOff)
	if recOff.Code != http.StatusOK {
		t.Fatalf("GET /roles offset: %d %s", recOff.Code, recOff.Body.String())
	}
	// Invalid pagination param fails with 400.
	reqBad := httptest.NewRequest(http.MethodGet, "/roles?limit=abc", nil).WithContext(adminCtx)
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("GET /roles?limit=abc: got %d, want 400", recBad.Code)
	}
	// Denied caller with cursor fails with 403.
	aliceCtx := bindUser(t, "alice")
	reqDeny := httptest.NewRequest(http.MethodGet, "/roles?limit=2", nil).WithContext(aliceCtx)
	recDeny := httptest.NewRecorder()
	h.ServeHTTP(recDeny, reqDeny)
	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("GET /roles denied: got %d, want 403", recDeny.Code)
	}
}
