package policy

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubGrantStore struct {
	*MemoryGrantStore
	roleIDsErr  error
	snapshotErr error
	snapshotAt  int
	snapshotHit int
}

func (s *stubGrantStore) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	if s.roleIDsErr != nil {
		return nil, s.roleIDsErr
	}
	return s.MemoryGrantStore.PrincipalRoleIDs(ctx, target, principal)
}

func (s *stubGrantStore) SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (Rules, error) {
	s.snapshotHit++
	if s.snapshotErr != nil && (s.snapshotAt == 0 || s.snapshotHit == s.snapshotAt) {
		return Rules{}, s.snapshotErr
	}
	return s.MemoryGrantStore.SnapshotRules(ctx, target, principal, roleIDs, permission)
}

func tenantScopeRef(id string) scope.ScopeRef {
	return scope.ScopeRef{TenantID: id, Kind: "tenant", ID: id}
}

func TestDefinitionsCoverageAndNilReceivers(t *testing.T) {
	if (PermissionDefinition{Code: "x"}).AllowsScopeKind("") {
		t.Fatalf("empty scopeKind must return false")
	}
	if err := RegisterManagementPermissions(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("RegisterManagementPermissions(nil): %v", err)
	}

	// Builder nil and error propagation.
	var nilBuilder *DefinitionBuilder
	nilBuilder.AddGroup(PermissionGroup{Name: "g"})
	nilBuilder.Add(PermissionDefinition{Code: "a", Group: "g"})
	if err := nilBuilder.Register(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nilBuilder.Register: %v", err)
	}
	if _, err := nilBuilder.Build(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nilBuilder.Build: %v", err)
	}

	// Empty group name & sticky error.
	b := NewDefinitionBuilder()
	b.AddGroup(PermissionGroup{Name: "   "})
	b.AddGroup(PermissionGroup{Name: "g2"}) // skipped due to sticky b.err
	if _, err := b.Build(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty group, got %v", err)
	}

	// Idempotent AddGroup & conflicting AddGroup.
	b = NewDefinitionBuilder()
	b.AddGroup(PermissionGroup{Name: "g", DisplayName: "G"})
	b.AddGroup(PermissionGroup{Name: "g", DisplayName: "G"}) // idempotent
	b.AddGroup(PermissionGroup{Name: "g", DisplayName: "Different"})
	if _, err := b.Build(); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for conflicting group, got %v", err)
	}

	// Add error cases: empty code/group, self-parent, duplicate code, empty scope kind.
	cases := []struct {
		name string
		fn   func(*DefinitionBuilder)
		want error
	}{
		{"empty code", func(b *DefinitionBuilder) { b.Add(PermissionDefinition{Code: "", Group: "g"}) }, ErrInvalid},
		{"self parent", func(b *DefinitionBuilder) { b.Add(PermissionDefinition{Code: "a", Group: "g", Parent: "a"}) }, ErrInvalid},
		{"duplicate code", func(b *DefinitionBuilder) {
			b.Add(PermissionDefinition{Code: "a", Group: "g"})
			b.Add(PermissionDefinition{Code: "a", Group: "g"})
		}, ErrConflict},
		{"empty scope kind", func(b *DefinitionBuilder) {
			b.Add(PermissionDefinition{Code: "a", Group: "g", AllowedScopeKinds: []string{"tenant", " "}})
		}, ErrInvalid},
	}
	for _, tc := range cases {
		b := NewDefinitionBuilder()
		tc.fn(b)
		b.Add(PermissionDefinition{Code: "ignored", Group: "g"}) // hits b.err != nil early return
		if _, err := b.Build(); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, err, tc.want)
		}
	}

	// Register error cases: nil provider, provider returning error, provider setting b.err.
	b = NewDefinitionBuilder()
	if err := b.Register(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Register(nil): %v", err)
	}
	boom := errors.New("provider boom")
	if _, err := NewRegistry(DefinitionProviderFunc(func(*DefinitionBuilder) error { return boom })); !errors.Is(err, boom) {
		t.Fatalf("NewRegistry provider err: %v", err)
	}
	b = NewDefinitionBuilder()
	if err := b.Register(DefinitionProviderFunc(func(b *DefinitionBuilder) error {
		b.Add(PermissionDefinition{Code: "", Group: ""})
		return nil
	})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Register sticky b.err: %v", err)
	}

	// Nil Registry receiver methods.
	var nilReg *Registry
	if _, ok := nilReg.Get("x"); ok {
		t.Fatalf("nilReg.Get should be false")
	}
	if nilReg.Has("x") {
		t.Fatalf("nilReg.Has should be false")
	}
	if err := nilReg.ValidateCode("x"); !errors.Is(err, ErrUndefinedPermission) {
		t.Fatalf("nilReg.ValidateCode: %v", err)
	}
	if nilReg.Ancestors("x") != nil || nilReg.Children("x") != nil || nilReg.Groups() != nil || nilReg.All() != nil || nilReg.Codes() != nil {
		t.Fatalf("expected nil slices from nil Registry")
	}

	// Valid Registry: ValidateCode, Groups, Codes, Children.
	reg, err := NewRegistry(DefinitionProviderFunc(RegisterManagementPermissions))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := reg.ValidateCode(PermissionPermissionsRead); err != nil {
		t.Fatalf("ValidateCode valid: %v", err)
	}
	if err := reg.ValidateCode("nope"); !errors.Is(err, ErrUndefinedPermission) {
		t.Fatalf("ValidateCode missing: %v", err)
	}
	if len(reg.Groups()) != 1 || len(reg.Codes()) != 2 || len(reg.Children(PermissionPermissionsRead)) != 1 {
		t.Fatalf("unexpected registry accessors: groups=%v codes=%v children=%v", reg.Groups(), reg.Codes(), reg.Children(PermissionPermissionsRead))
	}
}

func TestDecisionValidationAndMemoryGrantStoreCoverage(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	if ProviderKind("bogus").Valid() {
		t.Fatalf("expected invalid provider kind")
	}
	// Decision String, ParseDecision, MarshalText, UnmarshalText.
	for _, tc := range []struct {
		d Decision
		s string
	}{
		{Allow, "allow"},
		{Deny, "deny"},
		{Abstain, "abstain"},
	} {
		if tc.d.String() != tc.s {
			t.Fatalf("Decision(%d).String() = %q", tc.d, tc.d.String())
		}
		txt, err := tc.d.MarshalText()
		if err != nil || string(txt) != tc.s {
			t.Fatalf("MarshalText: %q err=%v", txt, err)
		}
		var parsed Decision
		if err := parsed.UnmarshalText(txt); err != nil || parsed != tc.d {
			t.Fatalf("UnmarshalText(%q): %v err=%v", txt, parsed, err)
		}
	}
	if d, err := ParseDecision(""); err != nil || d != Abstain {
		t.Fatalf("ParseDecision empty: %v err=%v", d, err)
	}
	var badD Decision
	if err := badD.UnmarshalText([]byte("invalid")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UnmarshalText invalid: %v", err)
	}

	tScope := tenantScopeRef("t1")
	tScope2 := tenantScopeRef("t2")
	u1 := scope.PrincipalRef{Kind: "user", ID: "u1"}

	// ValidateGrant error branches.
	for _, g := range []Grant{
		{Scope: tScope, Provider: ProviderKind("bad"), ProviderKey: "k", Permission: "p", Decision: Allow},
		{Scope: tScope, Provider: ProviderUser, ProviderKey: "k", Permission: "p", Decision: Decision(99)},
		{Scope: tScope, Provider: ProviderSystem, ProviderKey: "system", Permission: "p", Decision: Allow},
		{Scope: scope.ScopeRef{}, Provider: ProviderUser, ProviderKey: "k", Permission: "p", Decision: Allow},
	} {
		if err := ValidateGrant(g); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ValidateGrant(%+v): expected ErrInvalid, got %v", g, err)
		}
	}
	if err := ValidateGrant(Grant{Provider: ProviderSystem, ProviderKey: "system", Permission: "p", Decision: Allow}); err != nil {
		t.Fatalf("ValidateGrant system valid: %v", err)
	}

	store := NewMemoryGrantStore()
	// Fallback clock when clock == nil.
	store.clock = nil
	if store.now().IsZero() {
		t.Fatalf("expected non-zero time with nil clock")
	}

	// SetGrant error paths.
	if err := store.SetGrant(nil, Grant{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetGrant nil ctx")
	}
	if err := store.SetGrant(canceled, Grant{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SetGrant canceled")
	}
	if err := store.SetGrant(ctx, Grant{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetGrant invalid")
	}

	// Populate grants across scopes/providers and test ListGrants sorting + filtering.
	_ = store.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderUser, ProviderKey: "u1", Permission: "p.b", Decision: Allow})
	_ = store.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderUser, ProviderKey: "u1", Permission: "p.a", Decision: Allow})
	_ = store.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderRole, ProviderKey: "r2", Permission: "p.a", Decision: Allow})
	_ = store.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderRole, ProviderKey: "r1", Permission: "p.a", Decision: Allow})
	_ = store.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderTenant, ProviderKey: "t1", Permission: "p.a", Decision: Allow})
	_ = store.SetGrant(ctx, Grant{Scope: tScope2, Provider: ProviderUser, ProviderKey: "u1", Permission: "p.a", Decision: Allow})
	_ = store.SetGrant(ctx, Grant{Provider: ProviderSystem, ProviderKey: "system", Permission: "p.a", Decision: Allow})

	if _, err := store.ListGrants(nil, tScope, "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListGrants nil ctx")
	}
	if _, err := store.ListGrants(canceled, tScope, "", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListGrants canceled")
	}
	if _, err := store.ListGrants(ctx, tScope, ProviderKind("bad"), ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListGrants invalid provider")
	}
	allGrants, err := store.ListGrants(ctx, tScope, "", "")
	if err != nil || len(allGrants) != 5 {
		t.Fatalf("ListGrants all: len=%d err=%v", len(allGrants), err)
	}
	roleGrants, err := store.ListGrants(ctx, tScope, ProviderRole, "r1")
	if err != nil || len(roleGrants) != 1 || roleGrants[0].ProviderKey != "r1" {
		t.Fatalf("ListGrants filtered: %+v err=%v", roleGrants, err)
	}

	// SnapshotRules error paths and raw principal.ID / tenant / system fallback.
	if _, err := store.SnapshotRules(nil, tScope, u1, nil, "p.a"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SnapshotRules nil ctx")
	}
	if _, err := store.SnapshotRules(canceled, tScope, u1, nil, "p.a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("SnapshotRules canceled")
	}
	rules, err := store.SnapshotRules(ctx, tScope, u1, []string{"r1"}, "p.a")
	if err != nil || rules.User != Allow || rules.Tenant != Allow || rules.System != Allow || len(rules.Roles) != 1 {
		t.Fatalf("SnapshotRules unexpected: %+v err=%v", rules, err)
	}

	// Role CRUD error paths & ListRoles sorting.
	if _, err := store.CreateRole(nil, Role{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateRole nil ctx")
	}
	if _, err := store.CreateRole(canceled, Role{Scope: tScope, ID: "r1", Name: "R1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("CreateRole canceled")
	}
	r1, err := store.CreateRole(ctx, Role{Scope: tScope, ID: "r_b", Name: "Alpha"})
	if err != nil {
		t.Fatalf("CreateRole r_b: %v", err)
	}
	if _, err := store.CreateRole(ctx, Role{Scope: tScope, ID: "r_b", Name: "Other"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateRole dup ID: %v", err)
	}
	if _, err := store.CreateRole(ctx, Role{Scope: tScope, ID: "r_c", Name: "alpha"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateRole dup name: %v", err)
	}
	_, _ = store.CreateRole(ctx, Role{Scope: tScope, ID: "r_a", Name: "Beta"})
	_, _ = store.CreateRole(ctx, Role{Scope: tScope2, ID: "r_other", Name: "Other"})

	// UpdateRole errors.
	if _, err := store.UpdateRole(nil, r1, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateRole nil ctx")
	}
	if _, err := store.UpdateRole(canceled, r1, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateRole canceled")
	}
	if _, err := store.UpdateRole(ctx, Role{Scope: tScope, ID: "missing", Name: "X"}, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateRole missing: %v", err)
	}
	if _, err := store.UpdateRole(ctx, Role{Scope: tScope, ID: "r_b", Name: "beta"}, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateRole dup name: %v", err)
	}

	// DeleteRole, GetRole, ListRoles, AssignRole, UnassignRole, PrincipalRoleIDs errors.
	if err := store.DeleteRole(nil, tScope, "r_b"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteRole nil ctx")
	}
	if err := store.DeleteRole(canceled, tScope, "r_b"); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteRole canceled")
	}
	if err := store.DeleteRole(ctx, tScope, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteRole missing: %v", err)
	}

	if _, err := store.GetRole(nil, tScope, "r_b"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("GetRole nil ctx")
	}
	if _, err := store.GetRole(canceled, tScope, "r_b"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetRole canceled")
	}
	if _, err := store.GetRole(ctx, tScope, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRole missing: %v", err)
	}

	if _, err := store.ListRoles(nil, tScope); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ListRoles nil ctx")
	}
	if _, err := store.ListRoles(canceled, tScope); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListRoles canceled")
	}
	roles, err := store.ListRoles(ctx, tScope)
	if err != nil || len(roles) != 2 || roles[0].Name != "Alpha" || roles[1].Name != "Beta" {
		t.Fatalf("ListRoles unexpected: %+v err=%v", roles, err)
	}
	// Tie-break by ID when names match (insert directly into map for deterministic tie-break check).
	store.roles[roleKey{scope: tScope, roleID: "r_a2"}] = Role{Scope: tScope, ID: "r_a2", Name: "Alpha"}
	roles, _ = store.ListRoles(ctx, tScope)
	if len(roles) != 3 || roles[0].ID != "r_a2" || roles[1].ID != "r_b" {
		t.Fatalf("ListRoles tie-break failed: %+v", roles)
	}

	if err := store.AssignRole(nil, RoleAssignment{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("AssignRole nil ctx")
	}
	if err := store.AssignRole(canceled, RoleAssignment{Scope: tScope, Principal: u1, RoleID: "r_b"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("AssignRole canceled")
	}
	if err := store.AssignRole(ctx, RoleAssignment{Scope: tScope, Principal: u1, RoleID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AssignRole missing: %v", err)
	}
	if err := store.AssignRole(ctx, RoleAssignment{Scope: tScope, Principal: u1, RoleID: "r_b"}); err != nil {
		t.Fatalf("AssignRole first: %v", err)
	}
	if err := store.AssignRole(ctx, RoleAssignment{Scope: tScope, Principal: u1, RoleID: "r_b"}); err != nil {
		t.Fatalf("AssignRole idempotent: %v", err)
	}

	if err := store.UnassignRole(nil, tScope, u1, "r_b"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UnassignRole nil ctx")
	}
	if err := store.UnassignRole(canceled, tScope, u1, "r_b"); !errors.Is(err, context.Canceled) {
		t.Fatalf("UnassignRole canceled")
	}

	if _, err := store.PrincipalRoleIDs(nil, tScope, u1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PrincipalRoleIDs nil ctx")
	}
	if _, err := store.PrincipalRoleIDs(canceled, tScope, u1); !errors.Is(err, context.Canceled) {
		t.Fatalf("PrincipalRoleIDs canceled")
	}
}

func TestGrantAuthorizerAndManagerCoverage(t *testing.T) {
	reg, err := NewRegistry(
		DefinitionProviderFunc(RegisterManagementPermissions),
		DefinitionProviderFunc(func(b *DefinitionBuilder) error {
			b.Add(PermissionDefinition{Code: "org.only", Group: "org", AllowedScopeKinds: []string{"org.organization"}})
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	tScope := tenantScopeRef("t1")
	u1 := scope.PrincipalRef{Kind: "user", ID: "u1"}
	ctx := bindScopeCtx(t, "t1", "tenant", "t1", "u1")

	// Nil/unscoped GrantAuthorizer checks.
	var nilAuth *GrantAuthorizer
	if err := nilAuth.Authorize(ctx, PermissionPermissionsRead); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nilAuth.Authorize: %v", err)
	}
	if _, err := nilAuth.EffectivePermissions(ctx); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nilAuth.EffectivePermissions: %v", err)
	}

	baseStore := NewMemoryGrantStore()
	auth := &GrantAuthorizer{Store: baseStore, Registry: reg}
	if err := auth.Authorize(context.Background(), PermissionPermissionsRead); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped Authorize: %v", err)
	}
	if _, err := auth.EffectivePermissions(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unscoped EffectivePermissions: %v", err)
	}

	// Backend errors in GrantAuthorizer.
	boom := errors.New("store failure")
	errAuth := &GrantAuthorizer{Store: &stubGrantStore{MemoryGrantStore: baseStore, roleIDsErr: boom}, Registry: reg}
	if err := errAuth.Authorize(ctx, PermissionPermissionsManage); !errors.Is(err, boom) {
		t.Fatalf("Authorize roleIDsErr: %v", err)
	}
	if _, err := errAuth.EffectivePermissions(ctx); !errors.Is(err, boom) {
		t.Fatalf("EffectivePermissions roleIDsErr: %v", err)
	}

	// SnapshotRules error on ancestor check (1st call) vs direct check (2nd call).
	ancErrAuth := &GrantAuthorizer{Store: &stubGrantStore{MemoryGrantStore: baseStore, snapshotErr: boom, snapshotAt: 1}, Registry: reg}
	if err := ancErrAuth.Authorize(ctx, PermissionPermissionsManage); !errors.Is(err, boom) {
		t.Fatalf("Authorize ancestor snapshotErr: %v", err)
	}
	directErrAuth := &GrantAuthorizer{Store: &stubGrantStore{MemoryGrantStore: baseStore, snapshotErr: boom, snapshotAt: 2}, Registry: reg}
	if err := directErrAuth.Authorize(ctx, PermissionPermissionsManage); !errors.Is(err, boom) {
		t.Fatalf("Authorize direct snapshotErr: %v", err)
	}
	effErrAuth := &GrantAuthorizer{Store: &stubGrantStore{MemoryGrantStore: baseStore, snapshotErr: boom, snapshotAt: 1}, Registry: reg}
	if _, err := effErrAuth.EffectivePermissions(ctx); !errors.Is(err, boom) {
		t.Fatalf("EffectivePermissions snapshotErr: %v", err)
	}

	// NewManager validation.
	if _, err := NewManager(nil, reg, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NewManager nil store")
	}
	if _, err := NewManager(baseStore, nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NewManager nil registry")
	}

	mgr, err := NewManager(baseStore, reg, nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if mgr.Registry() != reg {
		t.Fatalf("Registry() mismatch")
	}

	// Unauthorized Manager calls fail with ErrDenied.
	if _, _, err := mgr.ListDefinitions(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListDefinitions denied: %v", err)
	}
	if _, err := mgr.ListGrants(ctx, "", ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListGrants denied: %v", err)
	}
	if _, err := mgr.ListRoles(ctx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListRoles denied: %v", err)
	}
	if _, err := mgr.UpdateRole(ctx, "r1", "R", "", 1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UpdateRole denied: %v", err)
	}
	if err := mgr.DeleteRole(ctx, "r1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("DeleteRole denied: %v", err)
	}
	if err := mgr.AssignRole(ctx, u1, "r1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AssignRole denied: %v", err)
	}
	if err := mgr.UnassignRole(ctx, u1, "r1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UnassignRole denied: %v", err)
	}

	// Grant permissions.read + permissions.manage to u1 and exercise Manager paths.
	_ = baseStore.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderUser, ProviderKey: PrincipalKey(u1), Permission: PermissionPermissionsRead, Decision: Allow})
	_ = baseStore.SetGrant(ctx, Grant{Scope: tScope, Provider: ProviderUser, ProviderKey: PrincipalKey(u1), Permission: PermissionPermissionsManage, Decision: Allow})

	groups, defs, err := mgr.ListDefinitions(ctx)
	if err != nil || len(groups) == 0 || len(defs) == 0 {
		t.Fatalf("ListDefinitions allowed: %v", err)
	}
	if err := mgr.SetGrant(ctx, ProviderSystem, "system", PermissionPermissionsRead, Allow); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("SetGrant system denied: %v", err)
	}
	if err := mgr.SetGrant(ctx, ProviderUser, PrincipalKey(u1), "org.only", Allow); !errors.Is(err, ErrInvalid) {
		t.Fatalf("SetGrant wrong scope kind: %v", err)
	}
	if err := mgr.SetGrant(ctx, ProviderRole, "no-such-role", PermissionPermissionsRead, Allow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetGrant missing role: %v", err)
	}
	if err := mgr.SetGrant(ctx, ProviderTenant, "ignored-key", PermissionPermissionsRead, Allow); err != nil {
		t.Fatalf("SetGrant tenant: %v", err)
	}
	grants, err := mgr.ListGrants(ctx, ProviderTenant, "")
	if err != nil || len(grants) != 1 || grants[0].ProviderKey != "t1" {
		t.Fatalf("ListGrants tenant: %+v err=%v", grants, err)
	}
	roles, err := mgr.ListRoles(ctx)
	if err != nil || len(roles) != 0 {
		t.Fatalf("ListRoles empty: %+v err=%v", roles, err)
	}
}
