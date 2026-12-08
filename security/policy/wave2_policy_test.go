package policy_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubAuthorizer map[string]bool

func (a stubAuthorizer) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

func bindPolicyScope(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	})
	bctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return bctx
}

func TestMemoryGrantStoreRoleQueriesCascadeDeleteAndCustomPermCodes(t *testing.T) {
	ctx := context.Background()
	store := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}

	// Create static & custom roles across two tenants.
	staticRole, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-static", Name: "Owner", IsStatic: true})
	if err != nil {
		t.Fatal(err)
	}
	customRole, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-ops", Name: "Ops Lead"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateRole(ctx, policy.Role{Scope: t2, ID: "r-other", Name: "Ops Lead"}); err != nil {
		t.Fatal(err)
	}

	u1 := scope.PrincipalRef{Kind: "user", ID: "u1"}
	u2 := scope.PrincipalRef{Kind: "user", ID: "u2"}
	svc1 := scope.PrincipalRef{Kind: "service", ID: "s1"}
	_ = store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: u1, RoleID: staticRole.ID})
	_ = store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: u1, RoleID: customRole.ID})
	_ = store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: u2, RoleID: customRole.ID})
	_ = store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: svc1, RoleID: customRole.ID})
	_ = store.AssignRole(ctx, policy.RoleAssignment{Scope: t2, Principal: u1, RoleID: "r-other"})
	_ = store.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderRole, ProviderKey: customRole.ID,
		Permission: "roles:read", Decision: policy.Allow,
	})

	// 1. GetRoleByName is case-insensitive and scope-isolated.
	found, err := store.GetRoleByName(ctx, t1, "  ops lead ")
	if err != nil || found.ID != customRole.ID {
		t.Fatalf("GetRoleByName = (%+v, %v)", found, err)
	}
	if _, err := store.GetRoleByName(ctx, t1, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("GetRoleByName missing = %v, want ErrNotFound", err)
	}
	if _, err := store.GetRoleByName(nil, t1, "ops"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("GetRoleByName nil ctx = %v", err)
	}

	// 2. RoleHolderCounts, RoleHolders, ListRoleAssignments.
	counts, err := store.RoleHolderCounts(ctx, t1)
	if err != nil || counts[staticRole.ID] != 1 || counts[customRole.ID] != 3 || len(counts) != 2 {
		t.Fatalf("RoleHolderCounts = (%v, %v)", counts, err)
	}
	holders, err := store.RoleHolders(ctx, t1, customRole.ID)
	if err != nil || len(holders) != 3 || holders[0] != svc1 || holders[1] != u1 || holders[2] != u2 {
		t.Fatalf("RoleHolders = (%v, %v)", holders, err)
	}
	assigns, err := store.ListRoleAssignments(ctx, t1)
	if err != nil || len(assigns) != 4 {
		t.Fatalf("ListRoleAssignments = (%v, %v)", assigns, err)
	}

	// 3. DeleteRole still rejects in-use role; DeleteRoleCascade rejects static role and cascades custom role.
	if err := store.DeleteRole(ctx, t1, customRole.ID); !errors.Is(err, policy.ErrRoleInUse) {
		t.Fatalf("DeleteRole in-use = %v, want ErrRoleInUse", err)
	}
	if err := store.DeleteRoleCascade(ctx, t1, staticRole.ID); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("DeleteRoleCascade static = %v, want ErrStaticRole", err)
	}
	if err := store.DeleteRoleCascade(ctx, t1, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("DeleteRoleCascade missing = %v, want ErrNotFound", err)
	}
	if err := store.DeleteRoleCascade(ctx, t1, customRole.ID); err != nil {
		t.Fatalf("DeleteRoleCascade custom = %v", err)
	}
	if _, err := store.GetRole(ctx, t1, customRole.ID); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("role still exists after cascade: %v", err)
	}
	if rem, _ := store.RoleHolders(ctx, t1, customRole.ID); len(rem) != 0 {
		t.Fatalf("assignments remain after cascade: %v", rem)
	}
	if grants, _ := store.ListGrants(ctx, t1, policy.ProviderRole, customRole.ID); len(grants) != 0 {
		t.Fatalf("grants remain after cascade: %v", grants)
	}

	// 4. Manager with WithPermissionCodes enforces custom read/manage codes on all methods.
	b := policy.NewDefinitionBuilder()
	b.AddGroup(policy.PermissionGroup{Name: "roles", DisplayName: "Roles"})
	b.Add(policy.PermissionDefinition{Code: "roles:read", Group: "roles", DisplayName: "Read Roles"})
	b.Add(policy.PermissionDefinition{Code: "roles:write", Group: "roles", DisplayName: "Write Roles"})
	reg, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	authz := stubAuthorizer{"roles:read": true, "roles:write": true}
	mgr, err := policy.NewManager(store, reg, authz, nil, policy.WithPermissionCodes("roles:read", "roles:write"))
	if err != nil {
		t.Fatal(err)
	}
	bctx := bindPolicyScope(t, "t1", "u1")

	created, err := mgr.CreateRole(bctx, "r-mgr", "Manager Role", "desc")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.AssignRole(bctx, u2, created.ID); err != nil {
		t.Fatal(err)
	}
	if r, err := mgr.GetRoleByName(bctx, "manager role"); err != nil || r.ID != created.ID {
		t.Fatalf("Manager.GetRoleByName = (%+v, %v)", r, err)
	}
	if c, err := mgr.RoleHolderCounts(bctx); err != nil || c[created.ID] != 1 {
		t.Fatalf("Manager.RoleHolderCounts = (%v, %v)", c, err)
	}
	if h, err := mgr.RoleHolders(bctx, created.ID); err != nil || !slices.Equal(h, []scope.PrincipalRef{u2}) {
		t.Fatalf("Manager.RoleHolders = (%v, %v)", h, err)
	}
	if a, err := mgr.ListRoleAssignments(bctx); err != nil || len(a) != 2 {
		t.Fatalf("Manager.ListRoleAssignments = (%v, %v)", a, err)
	}
	if err := mgr.DeleteRoleCascade(bctx, created.ID); err != nil {
		t.Fatalf("Manager.DeleteRoleCascade = %v", err)
	}

	// Denied when caller only holds default panGOlin codes instead of overridden codes.
	deniedMgr, err := policy.NewManager(store, reg, stubAuthorizer{
		policy.PermissionPermissionsRead:   true,
		policy.PermissionPermissionsManage: true,
	}, policy.WithPermissionCodes("roles:read", "roles:write"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deniedMgr.GetRoleByName(bctx, "Owner"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied GetRoleByName = %v", err)
	}
	if _, err := deniedMgr.RoleHolderCounts(bctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied RoleHolderCounts = %v", err)
	}
	if _, err := deniedMgr.RoleHolders(bctx, staticRole.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied RoleHolders = %v", err)
	}
	if _, err := deniedMgr.ListRoleAssignments(bctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied ListRoleAssignments = %v", err)
	}
	if err := deniedMgr.DeleteRoleCascade(bctx, staticRole.ID); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied DeleteRoleCascade = %v", err)
	}

	// Validation & canceled context edge cases on MemoryGrantStore.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.DeleteRoleCascade(cctx, t1, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteRoleCascade canceled = %v", err)
	}
	if err := store.DeleteRoleCascade(nil, t1, "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("DeleteRoleCascade nil ctx = %v", err)
	}
	if _, err := store.GetRoleByName(cctx, t1, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetRoleByName canceled = %v", err)
	}
	if _, err := store.RoleHolderCounts(nil, t1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("RoleHolderCounts nil ctx = %v", err)
	}
	if _, err := store.RoleHolderCounts(cctx, t1); !errors.Is(err, context.Canceled) {
		t.Fatalf("RoleHolderCounts canceled = %v", err)
	}
	if _, err := store.RoleHolders(nil, t1, "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("RoleHolders nil ctx = %v", err)
	}
	if _, err := store.RoleHolders(cctx, t1, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("RoleHolders canceled = %v", err)
	}
	if _, err := store.ListRoleAssignments(nil, t1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("ListRoleAssignments nil ctx = %v", err)
	}
	if _, err := store.ListRoleAssignments(cctx, t1); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListRoleAssignments canceled = %v", err)
	}
}
