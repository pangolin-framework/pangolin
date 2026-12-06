package policy

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAllowedRoleDenyPrecedence(t *testing.T) {
	cases := []struct {
		name  string
		rules Rules
		want  bool
	}{
		{"role-deny-beats-role-allow-after", Rules{Roles: []Decision{Allow, Deny}}, false},
		{"role-deny-beats-role-allow-before", Rules{Roles: []Decision{Deny, Allow}}, false},
		{"role-deny-beats-tenant-and-system-allow", Rules{Roles: []Decision{Deny}, Tenant: Allow, System: Allow}, false},
		{"role-allow-beats-tenant-deny", Rules{Roles: []Decision{Allow}, Tenant: Deny, System: Deny}, true},
		{"role-abstain-falls-to-tenant-deny", Rules{Roles: []Decision{Abstain}, Tenant: Deny, System: Allow}, false},
		{"user-allow-overrides-role-deny", Rules{User: Allow, Roles: []Decision{Deny}}, true},
		{"user-deny-overrides-everything", Rules{User: Deny, Roles: []Decision{Allow}, Tenant: Allow, System: Allow}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Allowed(tc.rules); got != tc.want {
				t.Fatalf("Allowed(%+v) = %v, want %v", tc.rules, got, tc.want)
			}
		})
	}
}

func TestSnapshotRulesExplicitDenyAndServiceCollision(t *testing.T) {
	ctx := context.Background()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	svcAlice := scope.PrincipalRef{Kind: "service", ID: "alice"}

	t.Run("bare-deny-overrides-canonical-allow", func(t *testing.T) {
		store := NewMemoryGrantStore()
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: PrincipalKey(alice), Permission: "books.write", Decision: Allow})
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: "alice", Permission: "books.write", Decision: Deny})
		rules, err := store.SnapshotRules(ctx, t1, alice, nil, "books.write")
		if err != nil {
			t.Fatalf("SnapshotRules: %v", err)
		}
		if rules.User != Deny || Allowed(rules) {
			t.Fatalf("expected explicit bare Deny to override canonical Allow, got %+v", rules)
		}
	})

	t.Run("canonical-deny-overrides-bare-allow", func(t *testing.T) {
		store := NewMemoryGrantStore()
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: "alice", Permission: "books.write", Decision: Allow})
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: PrincipalKey(alice), Permission: "books.write", Decision: Deny})
		rules, err := store.SnapshotRules(ctx, t1, alice, nil, "books.write")
		if err != nil {
			t.Fatalf("SnapshotRules: %v", err)
		}
		if rules.User != Deny || Allowed(rules) {
			t.Fatalf("expected canonical Deny to override bare Allow, got %+v", rules)
		}
	})

	t.Run("service-principal-never-matches-bare-user-id", func(t *testing.T) {
		store := NewMemoryGrantStore()
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: "alice", Permission: "books.write", Decision: Allow})
		rules, err := store.SnapshotRules(ctx, t1, svcAlice, nil, "books.write")
		if err != nil {
			t.Fatalf("SnapshotRules(service): %v", err)
		}
		if rules.User != Abstain || Allowed(rules) {
			t.Fatalf("service principal must not inherit bare user grant, got %+v", rules)
		}
		// Canonical service:alice grant DOES match service principal.
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: PrincipalKey(svcAlice), Permission: "books.write", Decision: Allow})
		rules, err = store.SnapshotRules(ctx, t1, svcAlice, nil, "books.write")
		if err != nil || rules.User != Allow || !Allowed(rules) {
			t.Fatalf("canonical service grant failed: rules=%+v err=%v", rules, err)
		}
	})

	t.Run("role-deny-blocks-authorizer-and-effective-permissions", func(t *testing.T) {
		reg, err := NewRegistry(DefinitionProviderFunc(func(b *DefinitionBuilder) error {
			b.Add(PermissionDefinition{Code: "books.read", Group: "books"})
			b.Add(PermissionDefinition{Code: "books.write", Group: "books", Parent: "books.read"})
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		store := NewMemoryGrantStore()
		_, _ = store.CreateRole(ctx, Role{Scope: t1, ID: "r-allow", Name: "AllowRole"})
		_, _ = store.CreateRole(ctx, Role{Scope: t1, ID: "r-deny", Name: "DenyRole"})
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderRole, ProviderKey: "r-allow", Permission: "books.read", Decision: Allow})
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderRole, ProviderKey: "r-allow", Permission: "books.write", Decision: Allow})
		_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderRole, ProviderKey: "r-deny", Permission: "books.write", Decision: Deny})
		_ = store.AssignRole(ctx, RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-allow"})
		_ = store.AssignRole(ctx, RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-deny"})

		auth := &GrantAuthorizer{Store: store, Registry: reg}
		aliceCtx := bindScopeCtx(t, "t1", "tenant", "t1", "alice")
		if err := auth.Authorize(aliceCtx, "books.read"); err != nil {
			t.Fatalf("expected books.read allowed, got %v", err)
		}
		if err := auth.Authorize(aliceCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected books.write denied by role deny, got %v", err)
		}
	})
}

func TestMemoryGrantStoreConcurrentAdversarial(t *testing.T) {
	ctx := context.Background()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	store := NewMemoryGrantStore()
	if _, err := store.CreateRole(ctx, Role{Scope: t1, ID: "r1", Name: "Role1"}); err != nil {
		t.Fatal(err)
	}
	_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: "alice", Permission: "p.secret", Decision: Deny})

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			<-start
			for j := 0; j < 25; j++ {
				if id%2 == 0 {
					_ = store.SetGrant(ctx, Grant{Scope: t1, Provider: ProviderUser, ProviderKey: PrincipalKey(alice), Permission: "p.secret", Decision: Allow})
				} else {
					rules, err := store.SnapshotRules(ctx, t1, alice, []string{"r1"}, "p.secret")
					if err != nil {
						t.Errorf("SnapshotRules: %v", err)
						return
					}
					if Allowed(rules) {
						t.Errorf("explicit bare Deny was bypassed concurrently: %+v", rules)
						return
					}
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()
}
