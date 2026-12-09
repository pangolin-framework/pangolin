package policy

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type testScopeProvider struct{ kind string }

func (p testScopeProvider) Kinds() []string { return []string{p.kind} }
func (p testScopeProvider) Resolve(_ context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: "1"}, nil
}
func (testScopeProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindScopeCtx(t *testing.T, tenant, kind, id, userID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenant, true
	}, testScopeProvider{kind: kind})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: kind, ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestPermissionDefinitionRegistry(t *testing.T) {
	b := NewDefinitionBuilder()
	if err := RegisterManagementPermissions(b); err != nil {
		t.Fatal(err)
	}
	b.AddGroup(PermissionGroup{Name: "books", DisplayName: "Books"}).
		Add(PermissionDefinition{Code: "books.read", Group: "books", AllowedScopeKinds: []string{"tenant", "org.organization"}}).
		Add(PermissionDefinition{Code: "books.write", Group: "books", Parent: "books.read", AllowedScopeKinds: []string{"org.organization"}})

	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !reg.Has("books.write") || reg.Has("books.delete") {
		t.Fatal("unexpected Has results")
	}
	if err := reg.ValidateCodes("books.read", "books.write", PermissionPermissionsRead); err != nil {
		t.Fatalf("ValidateCodes: %v", err)
	}
	if err := reg.ValidateCodes("books.read", "books.ghost"); !errors.Is(err, ErrUndefinedPermission) {
		t.Fatalf("expected ErrUndefinedPermission, got %v", err)
	}
	if err := reg.ValidateForScope("books.write", "tenant"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected scope restriction error, got %v", err)
	}
	if err := reg.ValidateForScope("books.write", "org.organization"); err != nil {
		t.Fatalf("expected org.organization allowed, got %v", err)
	}
	if anc := reg.Ancestors("books.write"); !slices.Equal(anc, []string{"books.read"}) {
		t.Fatalf("Ancestors = %v", anc)
	}
	if kids := reg.Children("books.read"); len(kids) != 1 || kids[0].Code != "books.write" {
		t.Fatalf("Children = %+v", kids)
	}

	// Duplicate code rejected.
	dup := NewDefinitionBuilder()
	dup.Add(PermissionDefinition{Code: "a", Group: "g"}).Add(PermissionDefinition{Code: "a", Group: "g"})
	if _, err := dup.Build(); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate code expected ErrConflict, got %v", err)
	}

	// Unknown parent rejected.
	orphan := NewDefinitionBuilder()
	orphan.Add(PermissionDefinition{Code: "a.child", Group: "g", Parent: "a.missing"})
	if _, err := orphan.Build(); !errors.Is(err, ErrUndefinedPermission) {
		t.Fatalf("unknown parent expected ErrUndefinedPermission, got %v", err)
	}

	// Cycle rejected.
	cyc := NewDefinitionBuilder()
	cyc.Add(PermissionDefinition{Code: "p1", Group: "g", Parent: "p2"}).
		Add(PermissionDefinition{Code: "p2", Group: "g", Parent: "p1"})
	if _, err := cyc.Build(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cycle expected ErrInvalid, got %v", err)
	}

	// Child widening parent's AllowedScopeKinds rejected.
	wide := NewDefinitionBuilder()
	wide.Add(PermissionDefinition{Code: "p", Group: "g", AllowedScopeKinds: []string{"tenant"}}).
		Add(PermissionDefinition{Code: "p.c", Group: "g", Parent: "p", AllowedScopeKinds: []string{"tenant", "org.organization"}})
	if _, err := wide.Build(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("widening scope kinds expected ErrInvalid, got %v", err)
	}
}

func TestGrantAuthorizerAndManager(t *testing.T) {
	reg, err := NewRegistry(
		DefinitionProviderFunc(RegisterManagementPermissions),
		DefinitionProviderFunc(func(b *DefinitionBuilder) error {
			b.Add(PermissionDefinition{Code: "books.read", Group: "books"})
			b.Add(PermissionDefinition{Code: "books.write", Group: "books", Parent: "books.read"})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	store := NewMemoryGrantStore()
	mgr, err := NewManager(store, reg, nil)
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindScopeCtx(t, "t1", "tenant", "t1", "admin")
	aliceCtx := bindScopeCtx(t, "t1", "tenant", "t1", "alice")
	otherTenantCtx := bindScopeCtx(t, "t2", "tenant", "t2", "alice")
	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	// Bootstrap admin permissions directly in store.
	if err := store.SetGrant(adminCtx, Grant{
		Scope:       t1Ref,
		Provider:    ProviderUser,
		ProviderKey: PrincipalKey(scope.PrincipalRef{Kind: "user", ID: "admin"}),
		Permission:  PermissionPermissionsManage,
		Decision:    Allow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetGrant(adminCtx, Grant{
		Scope:       t1Ref,
		Provider:    ProviderUser,
		ProviderKey: PrincipalKey(scope.PrincipalRef{Kind: "user", ID: "admin"}),
		Permission:  PermissionPermissionsRead,
		Decision:    Allow,
	}); err != nil {
		t.Fatal(err)
	}

	// Non-admin denied management calls.
	if _, err := mgr.CreateRole(aliceCtx, "editor", "Editor", "edits"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("non-admin CreateRole = %v, want ErrDenied", err)
	}

	// Create custom role, update with optimistic locking, assign to alice.
	role, err := mgr.CreateRole(adminCtx, "editor", "Editor", "initial")
	if err != nil || role.Version != 1 {
		t.Fatalf("CreateRole = (%+v, %v)", role, err)
	}
	if _, err := mgr.UpdateRole(adminCtx, "editor", "Book Editor", "updated", 99); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale UpdateRole = %v, want ErrConflict", err)
	}
	role, err = mgr.UpdateRole(adminCtx, "editor", "Book Editor", "updated", 1)
	if err != nil || role.Version != 2 || role.Name != "Book Editor" {
		t.Fatalf("UpdateRole = (%+v, %v)", role, err)
	}

	// Undefined permission rejected on SetGrant.
	if err := mgr.SetGrant(adminCtx, ProviderRole, "editor", "books.nonexistent", Allow); !errors.Is(err, ErrUndefinedPermission) {
		t.Fatalf("undefined permission grant = %v, want ErrUndefinedPermission", err)
	}

	if err := mgr.SetGrant(adminCtx, ProviderRole, "editor", "books.read", Allow); err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetGrant(adminCtx, ProviderRole, "editor", "books.write", Allow); err != nil {
		t.Fatal(err)
	}
	aliceRef := scope.PrincipalRef{Kind: "user", ID: "alice"}
	if err := mgr.AssignRole(adminCtx, aliceRef, "editor"); err != nil {
		t.Fatal(err)
	}

	// Role cannot be deleted while assigned.
	if err := mgr.DeleteRole(adminCtx, "editor"); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("DeleteRole in use = %v, want ErrRoleInUse", err)
	}

	// Alice is authorized in t1, denied in t2.
	if err := mgr.Authorizer().Authorize(aliceCtx, "books.write"); err != nil {
		t.Fatalf("alice books.write: %v", err)
	}
	if err := mgr.Authorizer().Authorize(otherTenantCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("t2 alice books.write = %v, want ErrDenied", err)
	}

	// Explicit user deny on ancestor books.read blocks child books.write too!
	if err := mgr.SetGrant(adminCtx, ProviderUser, PrincipalKey(aliceRef), "books.read", Deny); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Authorizer().Authorize(aliceCtx, "books.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("denied ancestor books.read = %v", err)
	}
	if err := mgr.Authorizer().Authorize(aliceCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("child under denied ancestor books.write = %v, want ErrDenied", err)
	}
	eff, err := mgr.EffectivePermissions(aliceCtx)
	if err != nil || len(eff) != 0 {
		t.Fatalf("EffectivePermissions with denied ancestor = (%v, %v), want empty", eff, err)
	}

	// Clearing user deny with Abstain restores role grants.
	if err := mgr.SetGrant(adminCtx, ProviderUser, PrincipalKey(aliceRef), "books.read", Abstain); err != nil {
		t.Fatal(err)
	}
	eff, err = mgr.EffectivePermissions(aliceCtx)
	if err != nil || !slices.Equal(eff, []string{"books.read", "books.write"}) {
		t.Fatalf("EffectivePermissions restored = (%v, %v)", eff, err)
	}

	// Unassign and delete custom role succeeds.
	if err := mgr.UnassignRole(adminCtx, aliceRef, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteRole(adminCtx, "editor"); err != nil {
		t.Fatalf("DeleteRole after unassign: %v", err)
	}

	// Static role protection.
	if _, err := store.CreateRole(adminCtx, Role{Scope: t1Ref, ID: "owner", Name: "Owner", IsStatic: true}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteRole(adminCtx, "owner"); !errors.Is(err, ErrStaticRole) {
		t.Fatalf("DeleteRole static = %v, want ErrStaticRole", err)
	}
	if _, err := mgr.UpdateRole(adminCtx, "owner", "Renamed", "desc", 1); !errors.Is(err, ErrStaticRole) {
		t.Fatalf("Rename static role = %v, want ErrStaticRole", err)
	}
}

func TestMemoryGrantStoreWithDeterministicClock(t *testing.T) {
	fake := clock.NewSentinelFake()
	store := NewMemoryGrantStore(WithGrantStoreClock(fake), WithGrantStoreClock(nil), nil)
	ctx := context.Background()
	ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	role, err := store.CreateRole(ctx, Role{Scope: ref, ID: "r1", Name: "Reviewer"})
	if err != nil {
		t.Fatal(err)
	}
	if !role.CreatedAt.Equal(clock.SentinelTime) || !role.UpdatedAt.Equal(clock.SentinelTime) {
		t.Fatalf("role timestamps = (%v, %v), want %v", role.CreatedAt, role.UpdatedAt, clock.SentinelTime)
	}

	fake.Advance(5 * time.Minute)
	if err := store.SetGrant(ctx, Grant{
		Scope:       ref,
		Provider:    ProviderRole,
		ProviderKey: "r1",
		Permission:  "books.read",
		Decision:    Allow,
	}); err != nil {
		t.Fatal(err)
	}
	grants, err := store.ListGrants(ctx, ref, ProviderRole, "r1")
	if err != nil || len(grants) != 1 || !grants[0].UpdatedAt.Equal(clock.SentinelTime.Add(5*time.Minute)) {
		t.Fatalf("grant timestamps = %+v err=%v", grants, err)
	}
}
