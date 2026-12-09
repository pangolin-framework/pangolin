package policy

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

type errGrantStore struct {
	GrantStore
	roleErr     error
	snapshotErr error
	failOnPerm  string
}

func (e errGrantStore) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	if e.roleErr != nil {
		return nil, e.roleErr
	}
	return e.GrantStore.PrincipalRoleIDs(ctx, target, principal)
}

func (e errGrantStore) SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (Rules, error) {
	if e.snapshotErr != nil && (e.failOnPerm == "" || e.failOnPerm == permission) {
		return Rules{}, e.snapshotErr
	}
	return e.GrantStore.SnapshotRules(ctx, target, principal, roleIDs, permission)
}

func TestGrantAuthorizerPrincipalAndRestrictionContracts(t *testing.T) {
	ctx := context.Background()
	b := NewDefinitionBuilder()
	b.AddGroup(PermissionGroup{Name: "deploy", DisplayName: "Deploy"})
	b.Add(PermissionDefinition{Code: "deploy.read", Group: "deploy"})
	b.Add(PermissionDefinition{Code: "deploy.write", Group: "deploy", Parent: "deploy.read"})
	b.Add(PermissionDefinition{Code: "org.only", Group: "deploy", AllowedScopeKinds: []string{"org.organization"}})
	reg, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryGrantStore()
	ga := &GrantAuthorizer{Store: store, Registry: reg}

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	keyP := scope.PrincipalRef{Kind: "service", ID: "apikey:k1"}

	// RulesExplicitlyDenied checks all 4 layers.
	if RulesExplicitlyDenied(Rules{User: Allow, Roles: []Decision{Allow}, Tenant: Allow, System: Allow}) {
		t.Fatal("all-allow rules reported explicitly denied")
	}
	for _, r := range []Rules{
		{User: Deny},
		{Roles: []Decision{Allow, Deny}},
		{Tenant: Deny},
		{System: Deny},
	} {
		if !RulesExplicitlyDenied(r) {
			t.Fatalf("RulesExplicitlyDenied(%+v) = false, want true", r)
		}
	}

	// Grant alice deploy.write without binding alice into ctx.
	if err := store.SetGrant(ctx, Grant{
		Scope: t1, Provider: ProviderUser, ProviderKey: PrincipalKey(alice),
		Permission: "deploy.write", Decision: Allow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := ga.AuthorizePrincipal(ctx, t1, alice, "deploy.write"); err != nil {
		t.Fatalf("AuthorizePrincipal(alice) = %v, want nil", err)
	}
	if err := ga.AuthorizePrincipal(ctx, t1, keyP, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AuthorizePrincipal(keyP without grant) = %v, want ErrDenied", err)
	}
	// Scope-kind restriction enforced on both AuthorizePrincipal and CheckRestrictions.
	if err := ga.AuthorizePrincipal(ctx, t1, alice, "org.only"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AuthorizePrincipal(org.only) = %v, want ErrDenied", err)
	}
	if err := ga.CheckRestrictions(ctx, t1, keyP, "org.only"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CheckRestrictions(org.only) = %v, want ErrDenied", err)
	}

	// CheckRestrictions succeeds when keyP has no explicit deny (even with no positive grant).
	if err := ga.CheckRestrictions(ctx, t1, keyP, "deploy.write"); err != nil {
		t.Fatalf("CheckRestrictions(no deny) = %v, want nil", err)
	}

	// Unified ancestor explicit-deny across Tenant layer blocks both AuthorizePrincipal and CheckRestrictions!
	if err := store.SetGrant(ctx, Grant{
		Scope: t1, Provider: ProviderTenant, ProviderKey: "t1",
		Permission: "deploy.read", Decision: Deny,
	}); err != nil {
		t.Fatal(err)
	}
	if err := ga.AuthorizePrincipal(ctx, t1, alice, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AuthorizePrincipal with tenant ancestor deny = %v, want ErrDenied", err)
	}
	if err := ga.CheckRestrictions(ctx, t1, keyP, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CheckRestrictions with tenant ancestor deny = %v, want ErrDenied", err)
	}

	// Direct explicit deny on target permission blocks CheckRestrictions.
	_ = store.SetGrant(ctx, Grant{
		Scope: t1, Provider: ProviderTenant, ProviderKey: "t1",
		Permission: "deploy.read", Decision: Abstain,
	})
	_ = store.SetGrant(ctx, Grant{
		Scope: t1, Provider: ProviderUser, ProviderKey: PrincipalKey(keyP),
		Permission: "deploy.write", Decision: Deny,
	})
	if err := ga.CheckRestrictions(ctx, t1, keyP, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CheckRestrictions with direct user deny = %v, want ErrDenied", err)
	}

	// Nil/invalid inputs fail closed.
	var nilGA *GrantAuthorizer
	if err := nilGA.AuthorizePrincipal(ctx, t1, alice, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil AuthorizePrincipal = %v", err)
	}
	if err := nilGA.CheckRestrictions(ctx, t1, keyP, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil CheckRestrictions = %v", err)
	}
	if err := ga.CheckRestrictions(ctx, t1, scope.PrincipalRef{Kind: "bad", ID: "x"}, "deploy.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("bad principal CheckRestrictions = %v", err)
	}

	// Store error propagation in CheckRestrictions (PrincipalRoleIDs, ancestor snapshot, target snapshot).
	boom := errors.New("store down")
	for _, tc := range []struct {
		name string
		es   errGrantStore
	}{
		{"roleErr", errGrantStore{GrantStore: store, roleErr: boom}},
		{"ancErr", errGrantStore{GrantStore: store, snapshotErr: boom, failOnPerm: "deploy.read"}},
		{"targetErr", errGrantStore{GrantStore: store, snapshotErr: boom, failOnPerm: "deploy.write"}},
	} {
		ega := &GrantAuthorizer{Store: tc.es, Registry: reg}
		if err := ega.CheckRestrictions(ctx, t1, keyP, "deploy.write"); !errors.Is(err, boom) {
			t.Fatalf("%s CheckRestrictions = %v, want boom", tc.name, err)
		}
	}
}
