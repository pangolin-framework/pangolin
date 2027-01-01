package policy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestPolicyManagerListRolesAndAssignmentsPage(t *testing.T) {
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
	)
	if err != nil {
		t.Fatal(err)
	}
	inner := policy.NewMemoryGrantStore()
	cached, err := policy.NewCachedGrantStore(inner, nil)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	_ = inner.SetGrant(context.Background(), policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: "user:admin",
		Permission: policy.PermissionPermissionsRead, Decision: policy.Allow,
	})
	_ = inner.SetGrant(context.Background(), policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: "user:admin",
		Permission: policy.PermissionPermissionsManage, Decision: policy.Allow,
	})
	mgr, err := policy.NewManager(cached, reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindTenantUser(t, "t1", "admin")
	t2Ctx := bindTenantUser(t, "t2", "admin")

	for _, id := range []string{"r1", "r2", "r3", "r4"} {
		if _, err := mgr.CreateRole(adminCtx, id, "Role "+id, ""); err != nil {
			t.Fatal(err)
		}
		if err := mgr.AssignRole(adminCtx, scope.PrincipalRef{Kind: "user", ID: "u" + id}, id); err != nil {
			t.Fatal(err)
		}
	}

	p1, err := mgr.ListRolesPage(adminCtx, paging.PageRequest{Limit: 2})
	if err != nil || p1.Total != 4 || !p1.HasMore || p1.Items[0].ID != "r1" || p1.Items[1].ID != "r2" {
		t.Fatalf("roles p1: %+v err=%v", p1, err)
	}
	p2, err := mgr.ListRolesPage(adminCtx, paging.PageRequest{Limit: 2, Cursor: p1.NextCursor})
	if err != nil || p2.HasMore || p2.Items[0].ID != "r3" || p2.Items[1].ID != "r4" {
		t.Fatalf("roles p2: %+v err=%v", p2, err)
	}
	if _, err := mgr.ListRolesPage(t2Ctx, paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, scope.ErrDenied) && !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("cross-tenant role cursor should fail: %v", err)
	}

	a1, err := mgr.ListRoleAssignmentsPage(adminCtx, paging.PageRequest{Limit: 2})
	if err != nil || a1.Total != 4 || !a1.HasMore || len(a1.Items) != 2 {
		t.Fatalf("assignments p1: %+v err=%v", a1, err)
	}
	a2, err := mgr.ListRoleAssignmentsPage(adminCtx, paging.PageRequest{Limit: 2, Cursor: a1.NextCursor})
	if err != nil || a2.HasMore || len(a2.Items) != 2 {
		t.Fatalf("assignments p2: %+v err=%v", a2, err)
	}
	if _, err := mgr.ListRoleAssignmentsPage(adminCtx, paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("cross-resource cursor should fail: %v", err)
	}
	if _, err := mgr.ListRolesPage(adminCtx, paging.PageRequest{Limit: 999}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("over-limit roles should fail: %v", err)
	}
	if _, err := mgr.ListRoleAssignmentsPage(adminCtx, paging.PageRequest{Limit: 999}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("over-limit assignments should fail: %v", err)
	}

	// Non-paged inner GrantStore exercises CachedGrantStore and Manager fallbacks.
	type legacyGrantStore struct{ policy.GrantStore }
	leg := legacyGrantStore{inner}
	cachedLeg, err := policy.NewCachedGrantStore(leg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cachedLeg.ListRolesPage(adminCtx, policy.RolePageQuery{Target: t1, Limit: 0}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("cachedLeg invalid role query: %v", err)
	}
	if _, _, err := cachedLeg.ListRoleAssignmentsPage(adminCtx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 0}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("cachedLeg invalid assignment query: %v", err)
	}
	cr1, _, err := cachedLeg.ListRolesPage(adminCtx, policy.RolePageQuery{Target: t1, Limit: 2})
	if err != nil || len(cr1) != 2 {
		t.Fatalf("cachedLeg roles p1: %+v err=%v", cr1, err)
	}
	cr2, _, err := cachedLeg.ListRolesPage(adminCtx, policy.RolePageQuery{Target: t1, Limit: 2, After: &policy.RoleCursor{Name: cr1[1].Name, ID: cr1[1].ID}})
	if err != nil || len(cr2) != 2 {
		t.Fatalf("cachedLeg roles p2: %+v err=%v", cr2, err)
	}
	crOff, _, err := cachedLeg.ListRolesPage(adminCtx, policy.RolePageQuery{Target: t1, Limit: 2, Offset: 2})
	if err != nil || len(crOff) != 2 {
		t.Fatalf("cachedLeg roles offset: %+v err=%v", crOff, err)
	}
	ca1, _, err := cachedLeg.ListRoleAssignmentsPage(adminCtx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2})
	if err != nil || len(ca1) != 2 {
		t.Fatalf("cachedLeg assignments p1: %+v err=%v", ca1, err)
	}
	ca2, _, err := cachedLeg.ListRoleAssignmentsPage(adminCtx, policy.RoleAssignmentPageQuery{
		Target: t1, Limit: 2,
		After: &policy.RoleAssignmentCursor{RoleID: ca1[1].RoleID, PrincipalKind: ca1[1].Principal.Kind, PrincipalID: ca1[1].Principal.ID, Origin: ca1[1].Origin},
	})
	if err != nil || len(ca2) != 2 {
		t.Fatalf("cachedLeg assignments p2: %+v err=%v", ca2, err)
	}
	caOff, _, err := cachedLeg.ListRoleAssignmentsPage(adminCtx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2, Offset: 2})
	if err != nil || len(caOff) != 2 {
		t.Fatalf("cachedLeg assignments offset: %+v err=%v", caOff, err)
	}
	legMgr, err := policy.NewManager(leg, reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	lm1, err := legMgr.ListRolesPage(adminCtx, paging.PageRequest{Limit: 2})
	if err != nil || len(lm1.Items) != 2 {
		t.Fatalf("legMgr roles p1: %+v err=%v", lm1, err)
	}
	if lm2, err := legMgr.ListRolesPage(adminCtx, paging.PageRequest{Limit: 2, Cursor: lm1.NextCursor}); err != nil || len(lm2.Items) != 2 {
		t.Fatalf("legMgr roles p2: %+v err=%v", lm2, err)
	}
	la1, err := legMgr.ListRoleAssignmentsPage(adminCtx, paging.PageRequest{Limit: 2})
	if err != nil || len(la1.Items) != 2 {
		t.Fatalf("legMgr assignments p1: %+v err=%v", la1, err)
	}
	if la2, err := legMgr.ListRoleAssignmentsPage(adminCtx, paging.PageRequest{Limit: 2, Cursor: la1.NextCursor}); err != nil || len(la2.Items) != 2 {
		t.Fatalf("legMgr assignments p2: %+v err=%v", la2, err)
	}
}

func bindTenantUser(t *testing.T, tid, uid string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: uid}, tid, true
	}, testTenantProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type testTenantProv struct{}

func (testTenantProv) Kinds() []string { return []string{"tenant"} }
func (testTenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (testTenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
