package http_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestRolesRejectMalformedPage(t *testing.T) {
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

	for _, q := range []string{"limit=%zz", "cursor=%zz", "limit=1&cursor=%zz"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/roles?"+q, nil).WithContext(adminCtx))
		if rec.Code != 400 {
			t.Error(q, rec.Code, rec.Body.String())
		}
	}
}
